package market

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"finador/internal/domain"

	"github.com/bpineau/pofo/pkg/datasets"
	"github.com/bpineau/pofo/pkg/marketdata"
)

// Pofo is the standard Source, backed by the pofo marketdata client: the
// same multi-source resolution and download chain (Yahoo, then Financial
// Times, then Morningstar via Boursorama) finador used to carry itself,
// plus pofo's pinned catalog of common assets. The client is cache-less on
// purpose: plaintext quote files on disk would reveal the holdings the
// encrypted book protects; the book stores the series and fetches
// incrementally instead.
type Pofo struct {
	Client *marketdata.Client
}

// Default is finador's standard market source.
func Default() *Pofo { return NewPofo() }

// NewPofo returns a ready-to-use pofo-backed Source.
func NewPofo() *Pofo {
	c := marketdata.NewClient("") // no disk cache: privacy first
	c.HTTP = &http.Client{Timeout: 15 * time.Second}
	return &Pofo{Client: c}
}

// Resolve finds the best instrument for a free query (ticker, ISIN or
// name) and returns its symbol and display name.
func (p *Pofo) Resolve(ctx context.Context, query string) (SymbolInfo, error) {
	candidates, err := p.Client.Search(ctx, query)
	if err != nil || len(candidates) == 0 {
		return SymbolInfo{}, errNotFound(query, err)
	}
	best := candidates[0]
	symbol := best.Symbol
	if symbol == "" {
		// An FT-pinned resolution has no quotable symbol: keep the query
		// (pofo resolves it again at fetch time through the same pin).
		symbol = query
	}
	return SymbolInfo{Symbol: symbol, Name: best.Name}, nil
}

func errNotFound(query string, err error) error {
	if err != nil {
		return err
	}
	return domain.ErrNotFound
}

// ids lists the identifiers to try, most precise first.
func (r Ref) ids() []string {
	ids := make([]string, 0, 2)
	if r.ISIN != "" {
		ids = append(ids, r.ISIN)
	}
	if r.Symbol != "" {
		ids = append(ids, r.Symbol)
	}
	return ids
}

// Daily returns closes and dividend events from `from` to today. Prices
// are RAW closes (dividends not reinvested): finador values holdings at
// market price and books dividends as cash, so adjusted closes would
// double-count income. The declared currency is enforced natively
// (NoConvert): converted twin-listing closes never splice cleanly into
// the persisted history.
func (p *Pofo) Daily(ctx context.Context, ref Ref, from domain.Date) (DailyData, error) {
	ids := ref.ids()
	if len(ids) == 0 {
		return DailyData{}, ErrNotCovered
	}
	s, err := p.Client.FetchAny(ctx, ids, marketdata.FetchOptions{
		From:      from.Time(),
		NoSim:     true,
		Raw:       true,
		Currency:  string(ref.Currency),
		NoConvert: ref.Currency != "",
	})
	if err != nil {
		return DailyData{}, err
	}
	return toDailyData(s), nil
}

// Latest returns the freshest available price: the live market quote when
// one exists, otherwise the last daily close (a fund NAV). A quote that
// only exists off-currency converts at its own timestamp - acceptable for
// a spot point, which the next real close overwrites.
func (p *Pofo) Latest(ctx context.Context, ref Ref) (Quote, error) {
	return p.latest(ctx, ref, false)
}

// latest is Latest with the extended-hours switch. Only a venue that runs
// pre/post sessions can answer one; everything else (a fund NAV, a daily
// close, a nowcast) comes back exactly as the regular call returns it.
func (p *Pofo) latest(ctx context.Context, ref Ref, extended bool) (Quote, error) {
	ids := ref.ids()
	if len(ids) == 0 {
		return Quote{}, ErrNotCovered
	}
	q, err := p.Client.LatestAny(ctx, ids, marketdata.QuoteOptions{
		Currency:      string(ref.Currency),
		ExtendedHours: extended,
	})
	if err != nil {
		return Quote{}, err
	}
	return quoteOf(q), nil
}

// quoteOf maps a pofo quote to finador's. A nowcast is an estimate and names
// no session: pofo leaves Session empty there, and nothing here invents one.
func quoteOf(q *marketdata.Quote) Quote {
	return Quote{
		Price:     q.Price,
		Time:      q.Time,
		Currency:  domain.Currency(q.Currency),
		Live:      q.Live,
		Estimated: q.Source == "nowcast",
		Session:   q.Session,
	}
}

// LatestBatch fetches the freshest price of many instruments: one live
// Yahoo quote call keyed on the declared tickers (the quote API answers
// exact symbols - no resolution, no twin-listing substitution), then the
// per-ref Latest fallback (ISIN first: FT/Morningstar NAV) for the rest.
// Every fallback failure is reported rather than dropped: the batch call
// can fail as a whole (an expired crumb, a throttled host) and the caller
// must be able to say so instead of quietly serving stale closes.
func (p *Pofo) LatestBatch(ctx context.Context, refs []Ref) BatchQuotes {
	return p.latestBatch(ctx, refs, false)
}

// LatestBatchExtended is LatestBatch with the extended-hours opt-in: on a
// venue that runs them, a pre-market or after-hours print newer than the
// regular session's last price wins, and the Quote names the session it came
// from. A European line, a fund NAV or a nowcast answers exactly as
// LatestBatch would. Off-hours prints are thin: they belong on screen, never
// in the persisted series (see SpotRefreshExtended).
func (p *Pofo) LatestBatchExtended(ctx context.Context, refs []Ref) BatchQuotes {
	return p.latestBatch(ctx, refs, true)
}

func (p *Pofo) latestBatch(ctx context.Context, refs []Ref, extended bool) BatchQuotes {
	symbols := make([]string, 0, len(refs))
	seen := map[string]bool{}
	batchSym := make(map[Ref]string, len(refs))
	for _, ref := range refs {
		sym, ok := batchYahooSymbol(ref)
		if !ok {
			continue
		}
		batchSym[ref] = sym
		if !seen[sym] {
			seen[sym] = true
			symbols = append(symbols, sym)
		}
	}
	var live map[string]marketdata.Quote
	if extended {
		live = p.Client.LatestBatchLiveExtended(ctx, symbols)
	} else {
		live = p.Client.LatestBatchLive(ctx, symbols)
	}
	out := BatchQuotes{Quotes: make(map[Ref]Quote, len(refs)), Errs: map[Ref]error{}}
	for _, ref := range refs {
		if sym, ok := batchSym[ref]; ok {
			if q, hit := live[sym]; hit &&
				(ref.Currency == "" || q.Currency == "" || strings.EqualFold(q.Currency, string(ref.Currency))) {
				out.Quotes[ref] = quoteOf(&q)
				continue
			}
		}
		q, err := p.latest(ctx, ref, extended)
		if err != nil {
			out.Errs[ref] = err
			continue
		}
		out.Quotes[ref] = q
	}
	return out
}

// batchYahooSymbol returns the Yahoo symbol to query in the v7 live batch for
// ref, or ("", false) when ref should go straight to the per-ref Latest path.
// A bare ticker pinned in pofo's catalog to a non-Yahoo source (e.g. FT for
// MTH/MTI/DBMFE, Airfund for FCPEs, iMGP for issuer NAVs) is excluded so a
// colliding US equity on Yahoo is never queried in its place.
func batchYahooSymbol(ref Ref) (string, bool) {
	if ref.Symbol == "" {
		return "", false
	}
	if strings.ContainsAny(ref.Symbol, ".=^:") {
		return ref.Symbol, true
	}
	a, ok := catalogAsset(ref)
	if !ok {
		return ref.Symbol, true
	}
	if a.Source != "" && a.Source != "yahoo" {
		return "", false
	}
	if a.Source == "yahoo" && a.Symbol != "" {
		if ref.Currency != "" && a.Currency != "" && !strings.EqualFold(a.Currency, string(ref.Currency)) {
			return "", false
		}
		return a.Symbol, true
	}
	return ref.Symbol, true
}

func catalogAsset(ref Ref) (datasets.Asset, bool) {
	if ref.ISIN != "" {
		if a, ok := marketdata.Lookup(ref.ISIN); ok {
			return a, true
		}
	}
	return marketdata.Lookup(ref.Symbol)
}

// Intraday returns 5-minute ticks for the current trading day. Yahoo is
// the only intraday source; unknown symbols map to ErrNotCovered.
func (p *Pofo) Intraday(ctx context.Context, ref Ref) (IntradayData, error) {
	if ref.Symbol == "" {
		return IntradayData{}, ErrNotCovered
	}
	s, err := p.Client.Intraday(ctx, ref.Symbol)
	if err != nil {
		if errors.Is(err, marketdata.ErrNotCovered) {
			return IntradayData{}, ErrNotCovered
		}
		return IntradayData{}, err
	}
	out := IntradayData{Currency: domain.Currency(s.Currency)}
	for _, pt := range s.Points {
		out.Points = append(out.Points, IntradayPoint{Time: pt.Time, Close: pt.Close})
	}
	return out, nil
}

// toDailyData maps a pofo series to finador's domain types. The nowcast tail
// goes first: pofo stamps EstimatedFrom on a fund priced once a day and
// published with a lag, and those points are estimates nobody has struck. The
// persisted history takes published prices only (see SpotRefresh).
func toDailyData(s *marketdata.Series) DailyData {
	s = s.WithoutEstimates()
	out := DailyData{Currency: domain.Currency(s.Currency)}
	for _, pt := range s.Points {
		out.Closes = append(out.Closes, domain.PricePoint{Date: domain.DateOf(pt.Date), Close: pt.Close})
	}
	for _, d := range s.Dividends {
		out.Dividends = append(out.Dividends, domain.DividendEvent{ExDate: domain.DateOf(d.Date), Amount: d.Amount})
	}
	return out
}

// NowcastProxy reads the proxy pofo's catalog names for the fund, by its
// ticker first, then its ISIN.
func (p *Pofo) NowcastProxy(ref Ref) (Proxy, bool) {
	for _, id := range []string{ref.Symbol, ref.ISIN} {
		if id == "" {
			continue
		}
		if np, ok := marketdata.NowcastProxyOf(id); ok {
			return Proxy{
				Symbol:   np.ID,
				Currency: domain.Currency(np.Currency),
				OnOpen:   np.Anchor == datasets.NowcastAnchorOpen,
			}, true
		}
	}
	return Proxy{}, false
}

// ProxyCloses fetches the proxy's adjusted daily closes in its own currency,
// the series pofo's own nowcast reads.
func (p *Pofo) ProxyCloses(ctx context.Context, px Proxy, from domain.Date) ([]domain.PricePoint, error) {
	s, err := p.Client.FetchExtended(ctx, px.Symbol, marketdata.FetchOptions{
		From: from.Time(), NoSim: true, Currency: string(px.Currency), NoConvert: true,
	})
	if err != nil {
		return nil, err
	}
	if s.Currency != "" && s.Currency != string(px.Currency) {
		return nil, fmt.Errorf("%s quotes in %s, not %s", px.Symbol, s.Currency, px.Currency)
	}
	return toDailyData(s).Closes, nil
}

// OpenFactors fetches the proxy's open-to-close factor of each session.
func (p *Pofo) OpenFactors(ctx context.Context, px Proxy, from domain.Date) ([]domain.PricePoint, error) {
	s, err := p.Client.OpenFactors(ctx, px.Symbol, from.Time())
	if err != nil {
		if errors.Is(err, marketdata.ErrNotCovered) {
			return nil, ErrNotCovered
		}
		return nil, err
	}
	return toDailyData(s).Closes, nil
}
