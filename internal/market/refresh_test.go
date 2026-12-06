package market

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"finador/internal/domain"
)

// fakeSource scripts the responses and records the calls.
type fakeSource struct {
	calls      []string                   // "DAILY sym from", "RESOLVE q", "LATEST sym"
	currencies map[string]domain.Currency // ref.Symbol → ref.Currency received
	daily      map[string]DailyData
	latest     map[string]Quote
	fail       map[string]bool
}

func (f *fakeSource) recordCurrency(ref Ref) {
	if f.currencies == nil {
		f.currencies = map[string]domain.Currency{}
	}
	f.currencies[refLabel(ref)] = ref.Currency
}

func (f *fakeSource) Resolve(_ context.Context, q string) (SymbolInfo, error) {
	f.calls = append(f.calls, "RESOLVE "+q)
	return SymbolInfo{Symbol: strings.ToUpper(q)}, nil
}

func (f *fakeSource) Daily(_ context.Context, ref Ref, from domain.Date) (DailyData, error) {
	key := refLabel(ref)
	f.calls = append(f.calls, "DAILY "+key+" "+from.String())
	f.recordCurrency(ref)
	if f.fail[key] {
		return DailyData{}, domain.ErrNotFound
	}
	// Like a real source, nothing before from: the overlap the restatement
	// canary reads is the one the fetch start really yields.
	d := f.daily[key]
	d.Closes = slices.DeleteFunc(slices.Clone(d.Closes), func(p domain.PricePoint) bool { return p.Date.Before(from) })
	return d, nil
}

func (f *fakeSource) Intraday(_ context.Context, _ Ref) (IntradayData, error) {
	return IntradayData{}, ErrNotCovered
}

func (f *fakeSource) Latest(_ context.Context, ref Ref) (Quote, error) {
	key := refLabel(ref)
	f.calls = append(f.calls, "LATEST "+key)
	f.recordCurrency(ref)
	if f.fail[key] {
		return Quote{}, domain.ErrNotFound
	}
	q, ok := f.latest[key]
	if !ok {
		return Quote{}, ErrNotCovered
	}
	return q, nil
}

func bookWithTrade(t *testing.T) *domain.Book {
	t.Helper()
	b := domain.NewBook()
	if err := b.AddAccount(&domain.Account{ID: "pea", Name: "PEA", Currency: domain.EUR}); err != nil {
		t.Fatal(err)
	}
	if err := b.AddAsset(&domain.Asset{ID: "cw8", Kind: domain.Security, Name: "CW8",
		Ticker: "CW8.PA", Currency: domain.EUR, Group: "actions"}); err != nil {
		t.Fatal(err)
	}
	b.Add(domain.Transaction{Date: mustDate("2026-05-15"), Account: "pea", Asset: "cw8",
		Kind: domain.Buy, Quantity: decimal.NewFromInt(10),
		Amount: domain.Money{Amount: decimal.NewFromInt(5500), Currency: domain.EUR}})
	return b
}

func TestRefreshBackfillsDeepPriceHistory(t *testing.T) {
	b := bookWithTrade(t)
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA":   {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 550}}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 1.1}}},
	}}
	sum := Refresh(context.Background(), b, src, false)
	if len(sum.Warnings) != 0 {
		t.Fatalf("warnings: %v", sum.Warnings)
	}
	// prices requested from the deep history floor (years back), not just from
	// the first transaction, so the price chart has real history to show.
	floor := domain.DateOf(domain.Today().Time().AddDate(-priceHistoryYears, 0, 0))
	wantCall := "DAILY CW8.PA " + floor.String()
	if !contains(src.calls, wantCall) {
		t.Errorf("appels = %v, attendu %q", src.calls, wantCall)
	}
	if b.Market.Price("cw8").HistFrom != floor {
		t.Errorf("HistFrom = %v, attendu %v", b.Market.Price("cw8").HistFrom, floor)
	}
	// series and FX cached, FetchedAt set to today
	if _, _, ok := b.Market.Price("cw8").At(mustDate("2026-05-15")); !ok {
		t.Error("série prix absente")
	}
	if _, _, ok := b.Market.FXSeries(domain.EUR).At(mustDate("2026-05-15")); !ok {
		t.Error("série FX absente")
	}
	if b.Market.Price("cw8").FetchedAt != domain.Today() {
		t.Error("FetchedAt non posé")
	}
}

func TestRefreshSkipsFreshSeries(t *testing.T) {
	b := bookWithTrade(t)
	b.Market.Price("cw8").FetchedAt = domain.Today()
	b.Market.FXSeries(domain.EUR).FetchedAt = domain.Today()
	src := &fakeSource{}
	Refresh(context.Background(), b, src, false)
	if len(src.calls) != 0 {
		t.Fatalf("séries fraîches refetchées: %v", src.calls)
	}
	// force overrides it
	src.daily = map[string]DailyData{"CW8.PA": {}, "EURUSD=X": {}}
	Refresh(context.Background(), b, src, true)
	if len(src.calls) != 2 {
		t.Fatalf("force inopérant: %v", src.calls)
	}
}

func TestSpotRefreshMergesTodayAndReportsQuotes(t *testing.T) {
	b := bookWithTrade(t)
	series := b.Market.Price("cw8")
	series.Merge([]domain.PricePoint{{Date: domain.Today(), Close: 550}})
	at := domain.Today().Time().Add(15 * time.Hour) // an intraday instant
	src := &fakeSource{latest: map[string]Quote{
		"CW8.PA":   {Price: 555.5, Time: at, Currency: domain.EUR, Live: true},
		"EURUSD=X": {Price: 1.12, Time: at, Currency: domain.USD, Live: true},
	}}

	sum := SpotRefresh(context.Background(), b, src)

	if len(sum.Warnings) != 0 {
		t.Fatalf("warnings: %v", sum.Warnings)
	}
	if close, _, ok := series.At(domain.Today()); !ok || close != 555.5 {
		t.Errorf("today's close = %v, want the live spot 555.5", close)
	}
	if rate, _, ok := b.Market.FXSeries(domain.EUR).At(domain.Today()); !ok || rate != 1.12 {
		t.Errorf("today's FX = %v, want the live spot 1.12", rate)
	}
	q, ok := sum.Quotes["cw8"]
	if !ok || !q.Live || !q.Time.Equal(at) {
		t.Errorf("quote metadata: %+v (ok=%v)", q, ok)
	}
	// A spot pass never stamps the daily fetch: Refresh stays due.
	if !b.Market.Price("cw8").FetchedAt.IsZero() {
		t.Error("SpotRefresh must not stamp FetchedAt")
	}
}

func TestSpotRefreshDegradesToWarnings(t *testing.T) {
	b := bookWithTrade(t)
	src := &fakeSource{fail: map[string]bool{"CW8.PA": true}}
	sum := SpotRefresh(context.Background(), b, src)
	// The failed asset warns; the unscripted FX is ErrNotCovered, which is a
	// normal condition (its last daily close stands) and stays silent.
	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "CW8.PA") {
		t.Fatalf("warnings = %v, want the failed asset only", sum.Warnings)
	}
	if len(sum.Quotes) != 0 {
		t.Fatalf("quotes = %v, want none", sum.Quotes)
	}
}

// batchSource wraps fakeSource with a scripted batch answer and counters.
type batchSource struct {
	fakeSource
	batch      map[Ref]Quote
	batchErrs  map[Ref]error
	batchCalls int
	batchRefs  int
}

func (b *batchSource) LatestBatch(_ context.Context, refs []Ref) BatchQuotes {
	b.batchCalls++
	b.batchRefs += len(refs)
	out := BatchQuotes{Quotes: map[Ref]Quote{}, Errs: map[Ref]error{}}
	for _, r := range refs {
		if q, ok := b.batch[r]; ok {
			out.Quotes[r] = q
			continue
		}
		if err, ok := b.batchErrs[r]; ok {
			out.Errs[r] = err
		}
	}
	return out
}

// TestSpotRefreshBatch: one batch call serves every ref; a miss is final
// (the batch already exhausted the source's fallbacks) - no per-ref retry,
// and a miss the source could not explain stays quiet: an instrument no
// provider covers must not warn on every command. The last close stands.
func TestSpotRefreshBatch(t *testing.T) {
	b := bookWithTrade(t) // cw8 (CW8.PA) + the EUR account → EURUSD=X ref
	at := domain.Today().Time().Add(15 * time.Hour)
	src := &batchSource{batch: map[Ref]Quote{
		{Symbol: "CW8.PA", Currency: domain.EUR}: {Price: 555.5, Time: at, Currency: domain.EUR, Live: true},
		// EURUSD=X deliberately absent from the batch: an authoritative miss.
	}}

	sum := SpotRefresh(context.Background(), b, src)

	if src.batchCalls != 1 || src.batchRefs != 2 {
		t.Fatalf("batch calls = %d (refs %d), want 1 call covering both refs", src.batchCalls, src.batchRefs)
	}
	if len(src.calls) != 0 {
		t.Fatalf("per-ref calls behind a batch = %v, want none", src.calls)
	}
	if len(sum.Warnings) != 0 {
		t.Fatalf("warnings: %v", sum.Warnings)
	}
	if close, _, ok := b.Market.Price("cw8").At(domain.Today()); !ok || close != 555.5 {
		t.Errorf("today's close = %v, want the batched spot 555.5", close)
	}
	if q, ok := sum.Quotes["cw8"]; !ok || !q.Live {
		t.Errorf("quote metadata: %+v (ok=%v)", q, ok)
	}
}

func TestRefreshIncrementalFrom(t *testing.T) {
	b := bookWithTrade(t)
	series := b.Market.Price("cw8")
	series.Merge([]domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 550}})
	series.HistFrom = mustDate("2010-01-01") // already back-filled deep
	src := &fakeSource{daily: map[string]DailyData{"CW8.PA": {}, "EURUSD=X": {}}}
	Refresh(context.Background(), b, src, false)
	// already deep enough: restarts from the LAST known close (it moves intraday)
	if !contains(src.calls, "DAILY CW8.PA 2026-06-01") {
		t.Errorf("appels = %v", src.calls)
	}
}

func TestRefreshWarnsAndContinues(t *testing.T) {
	b := bookWithTrade(t)
	if err := b.AddAsset(&domain.Asset{ID: "dead", Kind: domain.Security, Name: "Dead",
		Ticker: "DEAD.PA", Currency: domain.EUR}); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{
		daily: map[string]DailyData{"CW8.PA": {}, "EURUSD=X": {}},
		fail:  map[string]bool{"DEAD.PA": true},
	}
	sum := Refresh(context.Background(), b, src, false)
	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "DEAD.PA") {
		t.Fatalf("warnings = %v", sum.Warnings)
	}
	if !contains(src.calls, "DAILY EURUSD=X "+mustDate("2026-05-15").AddDays(-7).String()) {
		t.Errorf("le FX aurait dû être rafraîchi malgré l'échec: %v", src.calls)
	}
}

// A currency mismatch (the source served a twin listing on another
// exchange) must never poison the series: one foreign-currency point makes
// valuations and day moves wrong by the FX rate. Warn, skip, retry later.
func TestRefreshCurrencyMismatchSkipsMerge(t *testing.T) {
	b := bookWithTrade(t)
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": { // the asset is declared EUR
			Currency: domain.USD,
			Closes:   []domain.PricePoint{{Date: domain.Today(), Close: 599}},
		},
		"EURUSD=X": {},
	}}
	sum := Refresh(context.Background(), b, src, false)
	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "USD") {
		t.Fatalf("warnings = %v", sum.Warnings)
	}
	if len(b.Market.Price("cw8").Points) != 0 {
		t.Fatal("mismatched-currency closes were merged into the series")
	}
	if !b.Market.Price("cw8").FetchedAt.IsZero() {
		t.Fatal("a skipped merge must not stamp FetchedAt (retry later)")
	}
}

// The spot pass applies the same guard: a live quote in the wrong currency
// (a twin listing) is dropped, not merged.
func TestSpotRefreshCurrencyMismatchSkipsMerge(t *testing.T) {
	b := bookWithTrade(t)
	at := domain.Today().Time().Add(15 * time.Hour)
	src := &batchSource{batch: map[Ref]Quote{
		{Symbol: "CW8.PA", Currency: domain.EUR}: {Price: 25.44, Time: at, Currency: domain.USD, Live: true},
	}}
	sum := SpotRefresh(context.Background(), b, src)
	if len(b.Market.Price("cw8").Points) != 0 {
		t.Fatal("mismatched-currency spot was merged into the series")
	}
	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "USD") {
		t.Fatalf("warnings = %v", sum.Warnings)
	}
}

func contains(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// The twin-listing retry now lives in the Source (pofo's FetchAny under
// NoConvert); finador's contract is to hand the Source the declared
// currency on every ref, so it CAN enforce native lines.
func TestRefreshPassesDeclaredCurrencyToSource(t *testing.T) {
	b := bookWithTrade(t)
	src := &fakeSource{daily: map[string]DailyData{"CW8.PA": {}, "EURUSD=X": {}}}
	Refresh(context.Background(), b, src, false)
	if got := src.currencies["CW8.PA"]; got != domain.EUR {
		t.Errorf("asset ref currency = %q, want the declared EUR", got)
	}
	// FX series hold the USD value of one unit: the ref demands USD.
	if got := src.currencies["EURUSD=X"]; got != domain.USD {
		t.Errorf("FX ref currency = %q, want USD", got)
	}

	src2 := &fakeSource{latest: map[string]Quote{}}
	SpotRefresh(context.Background(), b, src2)
	if got := src2.currencies["CW8.PA"]; got != domain.EUR {
		t.Errorf("spot asset ref currency = %q, want the declared EUR", got)
	}
	if got := src2.currencies["EURUSD=X"]; got != domain.USD {
		t.Errorf("spot FX ref currency = %q, want USD", got)
	}
}

// A batch that could not serve a ref AND knows why must say so. Silence here
// is how a whole portfolio ends up showing yesterday's prices while every
// command reports success.
func TestSpotRefreshReportsBatchFailures(t *testing.T) {
	b := bookWithTrade(t)
	at := domain.Today().Time().Add(15 * time.Hour)
	src := &batchSource{
		batch:     map[Ref]Quote{{Symbol: "EURUSD=X", Currency: domain.USD}: {Price: 1.15, Time: at, Currency: domain.USD, Live: true}},
		batchErrs: map[Ref]error{{Symbol: "CW8.PA", Currency: domain.EUR}: errors.New("yahoo quote: HTTP 401")},
	}

	sum := SpotRefresh(context.Background(), b, src)

	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "HTTP 401") || !strings.Contains(sum.Warnings[0], "CW8.PA") {
		t.Fatalf("warnings = %v, want the failing ref and its reason", sum.Warnings)
	}
}

// A quote that is not today's live price still merges - it is the best known
// price - but it is reported as stale, so an explicit refresh can answer the
// only question that matters when a figure looks wrong: is this current?
func TestSpotRefreshFlagsStaleQuotes(t *testing.T) {
	b := bookWithTrade(t)
	now := domain.Today().Time().Add(15 * time.Hour)
	yesterday := domain.Today().AddDays(-1).Time()
	src := &batchSource{batch: map[Ref]Quote{
		{Symbol: "CW8.PA", Currency: domain.EUR}:   {Price: 555.5, Time: yesterday, Currency: domain.EUR, Live: false},
		{Symbol: "EURUSD=X", Currency: domain.USD}: {Price: 1.15, Time: now, Currency: domain.USD, Live: true},
	}}

	sum := SpotRefresh(context.Background(), b, src)

	if len(sum.Warnings) != 0 {
		t.Fatalf("a stale price is not a failure: %v", sum.Warnings)
	}
	if len(sum.Stale) != 1 || !strings.Contains(sum.Stale[0], "CW8.PA") {
		t.Fatalf("stale = %v, want only CW8.PA", sum.Stale)
	}
	if close, _, ok := b.Market.Price("cw8").At(domain.Today()); !ok || close != 555.5 {
		t.Errorf("the stale close must still be merged, got %v (ok=%v)", close, ok)
	}
}

// extendedBatchSource answers both batch shapes, recording which was used, so
// a test can prove the opt-in reaches the source (and only then).
type extendedBatchSource struct {
	batchSource
	extended      map[Ref]Quote
	extendedCalls int
}

func (e *extendedBatchSource) LatestBatchExtended(_ context.Context, refs []Ref) BatchQuotes {
	e.extendedCalls++
	out := BatchQuotes{Quotes: map[Ref]Quote{}, Errs: map[Ref]error{}}
	for _, r := range refs {
		if q, ok := e.extended[r]; ok {
			out.Quotes[r] = q
		}
	}
	return out
}

// TestSpotRefreshExtendedNeverStored: an off-hours print is reported for
// display and left out of the persisted series - the whole safety property of
// the opt-in. The regular pass on the same source is untouched.
func TestSpotRefreshExtendedNeverStored(t *testing.T) {
	cw8 := Ref{Symbol: "CW8.PA", Currency: domain.EUR}
	at := domain.Today().Time().Add(19*time.Hour + 59*time.Minute)
	newSrc := func() *extendedBatchSource {
		return &extendedBatchSource{
			batchSource: batchSource{batch: map[Ref]Quote{
				cw8: {Price: 550, Time: at, Currency: domain.EUR, Live: true, Session: "regular"},
			}},
			extended: map[Ref]Quote{
				cw8: {Price: 561, Time: at, Currency: domain.EUR, Live: true, Session: SessionPost},
			},
		}
	}

	// Opt-in ON: the post print is served, reported, and NOT merged.
	b := bookWithTrade(t)
	src := newSrc()
	sum := SpotRefreshExtended(context.Background(), b, src)
	if src.extendedCalls != 1 || src.batchCalls != 0 {
		t.Fatalf("calls: extended=%d regular=%d, want the extended batch only", src.extendedCalls, src.batchCalls)
	}
	q, ok := sum.Quotes["cw8"]
	if !ok || q.Price != 561 || q.Session != SessionPost || !q.Extended() {
		t.Fatalf("quote = %+v (ok=%v), want the post print", q, ok)
	}
	if _, _, ok := b.Market.Price("cw8").At(domain.Today()); ok {
		t.Error("the off-hours print reached the price series: it must never be stored")
	}
	if len(sum.Stale) != 0 {
		t.Errorf("stale = %v, want none: an off-hours print is today's", sum.Stale)
	}

	// Opt-in OFF on the same source: the regular batch, merged as before.
	b = bookWithTrade(t)
	src = newSrc()
	sum = SpotRefresh(context.Background(), b, src)
	if src.extendedCalls != 0 || src.batchCalls != 1 {
		t.Fatalf("calls: extended=%d regular=%d, want the regular batch only", src.extendedCalls, src.batchCalls)
	}
	if q := sum.Quotes["cw8"]; q.Price != 550 || q.Extended() {
		t.Fatalf("quote = %+v, want the regular 550", q)
	}
	if close, _, ok := b.Market.Price("cw8").At(domain.Today()); !ok || close != 550 {
		t.Errorf("today's close = %v (ok=%v), want the regular spot 550", close, ok)
	}
}

// TestSpotRefreshExtendedDegrades: a source that cannot serve off-hours
// prints keeps its regular batch rather than losing batching.
func TestSpotRefreshExtendedDegrades(t *testing.T) {
	b := bookWithTrade(t)
	at := domain.Today().Time().Add(15 * time.Hour)
	src := &batchSource{batch: map[Ref]Quote{
		{Symbol: "CW8.PA", Currency: domain.EUR}: {Price: 555.5, Time: at, Currency: domain.EUR, Live: true},
	}}
	sum := SpotRefreshExtended(context.Background(), b, src)
	if src.batchCalls != 1 {
		t.Fatalf("batch calls = %d, want 1", src.batchCalls)
	}
	if q, ok := sum.Quotes["cw8"]; !ok || q.Price != 555.5 || q.Extended() {
		t.Fatalf("quote = %+v (ok=%v), want the regular batched 555.5", q, ok)
	}
	if close, _, ok := b.Market.Price("cw8").At(domain.Today()); !ok || close != 555.5 {
		t.Errorf("today's close = %v, want it merged as usual", close)
	}
}

// TestSpotSummaryStale pins the two ways a "current" price is not current,
// told apart on purpose: a closed market still answers with a live field, so
// calling that "no live quote" would be plainly false.
func TestSpotSummaryStale(t *testing.T) {
	today := domain.Today()
	cases := []struct {
		name string
		q    Quote
		want string // "" = not stale
	}{
		{"live, traded today", Quote{Live: true, Time: today.Time().Add(15 * time.Hour)}, ""},
		{"live, market shut since yesterday", Quote{Live: true, Time: today.AddDays(-1).Time()}, "last traded"},
		{"a daily close, no live quote", Quote{Time: today.Time()}, "no live quote"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sum SpotSummary
			sum.stale("CW8.PA", tc.q)
			if tc.want == "" {
				if len(sum.Stale) != 0 {
					t.Fatalf("stale = %v, want none", sum.Stale)
				}
				return
			}
			if len(sum.Stale) != 1 || !strings.Contains(sum.Stale[0], tc.want) ||
				!strings.Contains(sum.Stale[0], "CW8.PA") {
				t.Fatalf("stale = %v, want one entry naming CW8.PA and %q", sum.Stale, tc.want)
			}
		})
	}
}

// An undated quote is refused on both legs: dated at the Unix epoch it would
// splice a 1970 point into the series, and nothing ever removes it.
func TestSpotRefreshRejectsUndatedQuotes(t *testing.T) {
	b := bookWithTrade(t)
	src := &batchSource{batch: map[Ref]Quote{
		{Symbol: "CW8.PA", Currency: domain.EUR}:   {Price: 555.5, Currency: domain.EUR, Live: true},
		{Symbol: "EURUSD=X", Currency: domain.USD}: {Price: 1.15, Currency: domain.USD, Live: true},
	}}

	sum := SpotRefresh(context.Background(), b, src)

	if len(sum.Warnings) != 2 {
		t.Fatalf("warnings = %v, want one per undated quote", sum.Warnings)
	}
	for _, w := range sum.Warnings {
		if !strings.Contains(w, "undated quote ignored") {
			t.Errorf("warning = %q, want it to name the reason", w)
		}
	}
	if len(sum.Quotes) != 0 {
		t.Errorf("quotes = %v, want none reported", sum.Quotes)
	}
	if _, _, ok := b.Market.Price("cw8").At(domain.Today()); ok {
		t.Error("an undated quote reached the price series")
	}
	if b.Market.SpotAt.IsZero() {
		t.Error("SpotAt must be stamped even when every quote is refused")
	}
}

// An off-hours FX print is dropped outright rather than reported: an FX series
// has no display path of its own, and a thin off-hours cross must not become
// the rate every conversion of the day uses.
func TestSpotRefreshExtendedDropsFXPrints(t *testing.T) {
	b := bookWithTrade(t)
	at := domain.Today().Time().Add(19 * time.Hour)
	eurusd := Ref{Symbol: "EURUSD=X", Currency: domain.USD}
	src := &extendedBatchSource{extended: map[Ref]Quote{
		eurusd: {Price: 1.15, Time: at, Currency: domain.USD, Live: true, Session: SessionPost},
	}}

	sum := SpotRefreshExtended(context.Background(), b, src)

	if len(sum.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none: a dropped print is not a failure", sum.Warnings)
	}
	if _, _, ok := b.Market.FXSeries(domain.EUR).At(domain.Today()); ok {
		t.Error("an off-hours cross entered the FX series")
	}
}

// An estimate (a nowcast: a fund nobody has priced today, carried forward by
// a listed proxy) is reported for display and never merged - no opt-in
// involved, no off-hours session claimed. It must not enter the persisted
// series, where it would outlive the day and be read as a close by perf and
// chart.
func TestSpotRefreshEstimateNeverStored(t *testing.T) {
	b := bookWithTrade(t)
	at := domain.Today().Time().Add(16 * time.Hour)
	src := &batchSource{batch: map[Ref]Quote{
		{Symbol: "CW8.PA", Currency: domain.EUR}: {
			Price: 71.15, Time: at, Currency: domain.EUR, Live: true, Estimated: true},
		{Symbol: "EURUSD=X", Currency: domain.USD}: {
			Price: 1.15, Time: at, Currency: domain.USD, Live: true, Estimated: true},
	}}

	sum := SpotRefresh(context.Background(), b, src)

	if len(sum.Warnings) != 0 {
		t.Fatalf("warnings = %v, want none: an estimate is not a failure", sum.Warnings)
	}
	q, ok := sum.Quotes["cw8"]
	if !ok || q.Price != 71.15 || !q.Estimated {
		t.Fatalf("quote = %+v (ok=%v), want the estimate reported for display", q, ok)
	}
	if _, _, ok := b.Market.Price("cw8").At(domain.Today()); ok {
		t.Error("the estimate reached the price series: it must never be stored")
	}
	if _, _, ok := b.Market.FXSeries(domain.EUR).At(domain.Today()); ok {
		t.Error("an estimated cross entered the FX series")
	}
	if len(sum.Stale) != 0 {
		t.Errorf("stale = %v, want none: an estimate prices today", sum.Stale)
	}
}

// TestRefLabel: warnings must name the instrument the user typed, and an
// instrument declared by ISIN alone still gets named.
func TestRefLabel(t *testing.T) {
	cases := []struct {
		ref  Ref
		want string
	}{
		{Ref{Symbol: "CW8.PA", ISIN: "FR0010315770"}, "CW8.PA"},
		{Ref{ISIN: "FR0010315770"}, "FR0010315770"},
		{Ref{}, ""},
	}
	for _, tc := range cases {
		if got := refLabel(tc.ref); got != tc.want {
			t.Errorf("refLabel(%+v) = %q, want %q", tc.ref, got, tc.want)
		}
	}
}

// TestFXFetchFrom: an FX series refreshes from its last close, back-fills from
// a week before the book's first transaction when it is empty, and falls back
// to a short window on a book with no history at all.
func TestFXFetchFrom(t *testing.T) {
	traded := bookWithTrade(t) // first transaction 2026-05-15
	filled := &domain.PriceSeries{HistFrom: mustDate("2026-05-08")}
	filled.Merge([]domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 1.1}})

	cases := []struct {
		name   string
		book   *domain.Book
		series *domain.PriceSeries
		want   domain.Date
	}{
		{"incremental from the last close", traded, filled, mustDate("2026-06-01")},
		{"back-fill a week before the first trade", traded, &domain.PriceSeries{}, mustDate("2026-05-08")},
		{"empty book: a short window", domain.NewBook(), &domain.PriceSeries{}, domain.Today().AddDays(-30)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fxFetchFrom(tc.book, tc.series); got != tc.want {
				t.Errorf("fxFetchFrom = %s, want %s", got, tc.want)
			}
		})
	}
}

// The price-history floor is a generous lookback, but a security bought
// before it must still be covered from a week before its first transaction:
// otherwise the position's own history has a hole no later run fills.
func TestPriceHistoryFloorReachesTheFirstTrade(t *testing.T) {
	b := bookWithTrade(t)
	old := domain.DateOf(domain.Today().Time().AddDate(-priceHistoryYears-2, 0, 0))
	b.Add(domain.Transaction{Date: old, Account: "pea", Asset: "cw8",
		Kind: domain.Buy, Quantity: decimal.NewFromInt(1),
		Amount: domain.Money{Amount: decimal.NewFromInt(100), Currency: domain.EUR}})

	if got, want := priceHistoryFloor(b, "cw8"), old.AddDays(-7); got != want {
		t.Errorf("floor = %s, want %s (a week before the oldest trade)", got, want)
	}
	// Another asset's trades never deepen this one's floor.
	deep := domain.DateOf(domain.Today().Time().AddDate(-priceHistoryYears, 0, 0))
	if got := priceHistoryFloor(b, "other"); got != deep {
		t.Errorf("floor of an untraded asset = %s, want the %d-year lookback %s",
			got, priceHistoryYears, deep)
	}
}

// TestPriceFetchFromFloorThenIncremental: deep history is (back-)filled once,
// then every run refreshes from the close before the last point - the last
// one still moves intraday, so it is no settled overlap for the canary.
func TestPriceFetchFromFloorThenIncremental(t *testing.T) {
	b := bookWithTrade(t)
	floor := priceHistoryFloor(b, "cw8")
	s := &domain.PriceSeries{}

	if got := priceFetchFrom(b, "cw8", s); got != floor {
		t.Fatalf("first fetch from %s, want the floor %s", got, floor)
	}
	// Deep enough but empty (a security younger than the floor): the floor
	// again, and never a re-request deeper than it.
	s.HistFrom = floor
	if got := priceFetchFrom(b, "cw8", s); got != floor {
		t.Fatalf("empty deep series fetches from %s, want %s", got, floor)
	}
	s.Merge([]domain.PricePoint{{Date: mustDate("2026-06-02"), Close: 100}})
	if got := priceFetchFrom(b, "cw8", s); got != mustDate("2026-06-02") {
		t.Fatalf("incremental fetch from %s, want the only close", got)
	}
	s.Merge([]domain.PricePoint{{Date: mustDate("2026-06-03"), Close: 101}})
	if got := priceFetchFrom(b, "cw8", s); got != mustDate("2026-06-02") {
		t.Fatalf("incremental fetch from %s, want the close before the last point", got)
	}
}

// TestMergeDividends: events are upserted by ex-date and kept sorted, so a
// re-fetch that restates an amount corrects it instead of doubling the income.
func TestMergeDividends(t *testing.T) {
	var m domain.MarketData
	mergeDividends(&m, "cw8", nil)
	if m.Dividends != nil {
		t.Fatalf("an empty fetch allocated %v", m.Dividends)
	}

	mergeDividends(&m, "cw8", []domain.DividendEvent{
		{ExDate: mustDate("2026-06-03"), Amount: 0.5},
		{ExDate: mustDate("2026-03-02"), Amount: 0.4},
	})
	// A later fetch restates June and adds one in between.
	mergeDividends(&m, "cw8", []domain.DividendEvent{
		{ExDate: mustDate("2026-06-03"), Amount: 0.55},
		{ExDate: mustDate("2026-04-01"), Amount: 0.45},
	})

	got := m.Dividends["cw8"]
	want := []domain.DividendEvent{
		{ExDate: mustDate("2026-03-02"), Amount: 0.4},
		{ExDate: mustDate("2026-04-01"), Amount: 0.45},
		{ExDate: mustDate("2026-06-03"), Amount: 0.55},
	}
	if len(got) != len(want) {
		t.Fatalf("dividends = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("dividend %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// Refresh feeds the dividend map through the same path: one fetch, both
// series and events, and nothing merged when the currency check rejects it.
func TestRefreshStoresDividends(t *testing.T) {
	b := bookWithTrade(t)
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": {Currency: domain.EUR,
			Closes:    []domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 550}},
			Dividends: []domain.DividendEvent{{ExDate: mustDate("2026-06-01"), Amount: 1.25}}},
	}}

	Refresh(context.Background(), b, src, false)

	evs := b.Market.Dividends["cw8"]
	if len(evs) != 1 || evs[0].Amount != 1.25 {
		t.Fatalf("dividends = %+v, want the fetched event", evs)
	}
}

// Only quoted securities are fetched: a property has no market, and a
// security whose ticker is unknown has nothing to fetch it by. Neither may
// cost a request, on either pass.
func TestRefreshSkipsUnquotableAssets(t *testing.T) {
	b := bookWithTrade(t)
	if err := b.AddAsset(&domain.Asset{ID: "flat", Kind: domain.Property, Name: "Flat",
		Currency: domain.EUR, Group: "immo"}); err != nil {
		t.Fatal(err)
	}
	if err := b.AddAsset(&domain.Asset{ID: "opaque", Kind: domain.Security, Name: "Unlisted fund",
		Currency: domain.EUR, Group: "actions"}); err != nil {
		t.Fatal(err)
	}
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 550}}},
	}}

	Refresh(context.Background(), b, src, false)
	SpotRefresh(context.Background(), b, src)

	for _, call := range src.calls {
		if strings.Contains(call, "flat") || strings.Contains(call, "opaque") {
			t.Errorf("unquotable asset fetched: %q", call)
		}
	}
	// One daily fetch per quoted security plus the FX cross, then one spot
	// call each: nothing for the property or the tickerless fund.
	if len(src.calls) != 4 {
		t.Errorf("calls = %v, want 2 daily + 2 spot", src.calls)
	}
}

// An FX leg fails exactly like a price leg: a warning, the cached rate left
// alone, and the pass carrying on with the rest.
func TestRefreshFXFailureWarns(t *testing.T) {
	b := bookWithTrade(t)
	src := &fakeSource{
		daily: map[string]DailyData{
			"CW8.PA": {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 550}}},
		},
		fail: map[string]bool{"EURUSD=X": true},
	}

	sum := Refresh(context.Background(), b, src, false)

	if len(sum.Fetched) != 1 || sum.Fetched[0] != "CW8.PA" {
		t.Errorf("fetched = %v, want the price leg to have succeeded", sum.Fetched)
	}
	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "EURUSD=X") {
		t.Fatalf("warnings = %v, want the FX failure", sum.Warnings)
	}
	if b.Market.FXSeries(domain.EUR).FetchedAt == domain.Today() {
		t.Error("a failed FX leg must stay unstamped so a later run retries")
	}
}

// An FX series holds the USD value of one unit: a cross served in any other
// currency would corrupt every conversion, so it is refused on both passes
// rather than merged.
func TestRefreshFXOffCurrencyRefused(t *testing.T) {
	eur := Ref{Symbol: "EURUSD=X", Currency: domain.USD}
	at := domain.Today().Time().Add(15 * time.Hour)

	b := bookWithTrade(t)
	src := &fakeSource{daily: map[string]DailyData{
		// The cross answers in EUR: nonsense for a EUR->USD rate.
		"EURUSD=X": {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 1.15}}},
	}}
	sum := Refresh(context.Background(), b, src, false)
	if len(sum.Warnings) != 1 || !strings.Contains(sum.Warnings[0], "USD expected") {
		t.Fatalf("warnings = %v, want the off-currency cross refused", sum.Warnings)
	}
	if _, _, ok := b.Market.FXSeries(domain.EUR).At(mustDate("2026-06-01")); ok {
		t.Error("an off-currency cross reached the FX series")
	}

	b = bookWithTrade(t)
	spot := &batchSource{batch: map[Ref]Quote{
		eur: {Price: 1.15, Time: at, Currency: domain.EUR, Live: true},
	}}
	ssum := SpotRefresh(context.Background(), b, spot)
	if len(ssum.Warnings) != 1 || !strings.Contains(ssum.Warnings[0], "USD expected") {
		t.Fatalf("warnings = %v, want the off-currency spot refused", ssum.Warnings)
	}
	if _, _, ok := b.Market.FXSeries(domain.EUR).At(domain.Today()); ok {
		t.Error("an off-currency spot reached the FX series")
	}
}

// A share split (or any redenomination) makes the source restate its whole
// history. An incremental fetch starts at the last cached point, so merging
// the answer left the old scale in front of the new one: a permanent cliff
// that every valuation and every TWR read as a session that never happened.
// The overlap day is the canary: when it comes back at another price, the
// series is rebuilt from the deep floor.
func TestRefreshRebuildsRestatedHistory(t *testing.T) {
	b := bookWithTrade(t)
	s := b.Market.Price("cw8")
	s.Merge([]domain.PricePoint{
		{Date: mustDate("2026-05-15"), Close: 400},
		{Date: mustDate("2026-05-18"), Close: 404},
		{Date: mustDate("2026-05-19"), Close: 408},
	})
	s.HistFrom = mustDate("2016-05-15")
	s.FetchedAt = mustDate("2026-05-19")

	// 4:1 split on 05-20: every close the source serves is now split-adjusted,
	// the overlap day 05-19 included (408 becomes 102).
	deep := []domain.PricePoint{
		{Date: mustDate("2026-05-15"), Close: 100},
		{Date: mustDate("2026-05-18"), Close: 101},
		{Date: mustDate("2026-05-19"), Close: 102},
		{Date: mustDate("2026-05-20"), Close: 103},
	}
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA":   {Currency: domain.EUR, Closes: deep},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-20"), Close: 1.1}}},
	}}
	sum := Refresh(context.Background(), b, src, true)

	if len(s.Points) != len(deep) {
		t.Fatalf("series = %+v, expected the rebuilt %d points", s.Points, len(deep))
	}
	for i, p := range s.Points {
		if p != deep[i] {
			t.Fatalf("point %d = %+v, expected %+v", i, p, deep[i])
		}
	}
	before, _, _ := s.At(mustDate("2026-05-18"))
	after, _, _ := s.At(mustDate("2026-05-20"))
	if after/before < 0.9 {
		t.Errorf("cliff left in the series: %v then %v", before, after)
	}
	if !strings.Contains(strings.Join(sum.Warnings, "\n"), "restated") {
		t.Errorf("warnings = %v, expected the restatement to be named", sum.Warnings)
	}
}

// The canary must not fire on an ordinary incremental refresh: the overlap
// day comes back at the same close, and the cached history is kept.
func TestRefreshKeepsHistoryWhenOverlapAgrees(t *testing.T) {
	b := bookWithTrade(t)
	s := b.Market.Price("cw8")
	s.Merge([]domain.PricePoint{
		{Date: mustDate("2026-05-18"), Close: 404},
		{Date: mustDate("2026-05-19"), Close: 408},
	})
	s.HistFrom = mustDate("2016-05-15")
	s.FetchedAt = mustDate("2026-05-19")

	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": {Currency: domain.EUR, Closes: []domain.PricePoint{
			{Date: mustDate("2026-05-19"), Close: 408.02}, // a cent of drift, not a split
			{Date: mustDate("2026-05-20"), Close: 411},
		}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-20"), Close: 1.1}}},
	}}
	sum := Refresh(context.Background(), b, src, true)
	if len(s.Points) != 3 {
		t.Fatalf("series = %+v, expected the history kept and one point appended", s.Points)
	}
	if strings.Contains(strings.Join(sum.Warnings, "\n"), "restated") {
		t.Errorf("warnings = %v, expected no restatement", sum.Warnings)
	}
	// Exactly one daily call per instrument: no deep re-fetch.
	if n := strings.Count(strings.Join(src.calls, "\n"), "DAILY CW8.PA"); n != 1 {
		t.Errorf("calls = %v, expected a single CW8.PA fetch", src.calls)
	}
}

// The last cached point is often no close at all: the spot pass merges the
// live price struck mid-session under today's date, and the next day's
// refresh then serves that day's real close. A stock that moved more than 2 %
// after the pass made the canary compare a 10:00 print with a close, cry
// "restated (split or redenomination) - check the ledger quantities" and
// re-fetch ten years. The canary must read a settled close: the one before.
func TestRefreshCanaryIgnoresTheSpotPrint(t *testing.T) {
	b := bookWithTrade(t)
	s := b.Market.Price("cw8")
	s.Merge([]domain.PricePoint{
		{Date: mustDate("2026-05-18"), Close: 404},
		{Date: mustDate("2026-05-19"), Close: 408}, // spot at 10:00, the day closed at 396
	})
	s.HistFrom = mustDate("2016-05-15")
	s.FetchedAt = mustDate("2026-05-19")

	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": {Currency: domain.EUR, Closes: []domain.PricePoint{
			{Date: mustDate("2026-05-18"), Close: 404},
			{Date: mustDate("2026-05-19"), Close: 396},
			{Date: mustDate("2026-05-20"), Close: 399},
		}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-20"), Close: 1.1}}},
	}}
	sum := Refresh(context.Background(), b, src, true)
	if strings.Contains(strings.Join(sum.Warnings, "\n"), "restated") {
		t.Errorf("warnings = %v, expected no restatement", sum.Warnings)
	}
	if n := strings.Count(strings.Join(src.calls, "\n"), "DAILY CW8.PA"); n != 1 {
		t.Errorf("calls = %v, expected a single CW8.PA fetch", src.calls)
	}
	if c, _, _ := s.At(mustDate("2026-05-19")); c != 396 {
		t.Errorf("05-19 = %v, expected the real close 396 over the spot print", c)
	}
}

// A currency no account and no asset declares still needs a rate: a fee, a
// deposit or a dividend booked in it is money the valuation must cross. When
// the refresh does not fetch that pair, the amount finds no rate and the
// valuation either refuses the total or counts the line as zero.
func TestNeededCurrenciesIncludeTransactionCurrencies(t *testing.T) {
	b := bookWithTrade(t) // EUR account, EUR asset
	b.Add(domain.Transaction{Date: mustDate("2026-05-20"), Account: "pea", Asset: "cw8",
		Kind: domain.Fee, Amount: domain.Money{Amount: decimal.NewFromInt(10000), Currency: "JPY"}})
	b.Add(domain.Transaction{Date: mustDate("2026-05-21"), Account: "pea",
		Kind: domain.Deposit, Amount: domain.Money{Amount: decimal.NewFromInt(500), Currency: "CHF"}})
	b.Add(domain.Transaction{Date: mustDate("2026-05-22"), Account: "pea",
		Kind: domain.Statement, Amount: domain.Money{Amount: decimal.NewFromInt(900), Currency: "SEK"}})

	got := neededCurrencies(b)
	for _, want := range []domain.Currency{"CHF", "JPY", "SEK"} {
		if !slices.Contains(got, want) {
			t.Errorf("neededCurrencies = %v, missing %s", got, want)
		}
	}
	if slices.Contains(got, domain.USD) || slices.Contains(got, domain.Currency("")) {
		t.Errorf("neededCurrencies = %v, the USD pivot and the empty currency must not be listed", got)
	}
	if !slices.IsSorted(got) {
		t.Errorf("neededCurrencies = %v, expected sorted output", got)
	}
}

// The configured display currency may appear on no account, asset or record;
// Refresh must still cover it so its rate stays current, and RefreshFX must
// refresh an ad-hoc display currency incrementally on later days.
func TestDisplayCurrencyFXIsRefreshed(t *testing.T) {
	b := bookWithTrade(t) // EUR account, EUR asset
	b.Config["currency"] = "GBP"

	if got := neededCurrencies(b); !slices.Contains(got, "GBP") {
		t.Fatalf("neededCurrencies = %v, missing configured display currency GBP", got)
	}

	// Simulate an ad-hoc CHF display currency fetched yesterday: RefreshFX
	// must fetch incrementally from its last cached point rather than freezing.
	yesterday := domain.Today().AddDays(-1)
	floor := fxHistoryFloor(b)
	chf := b.Market.FXSeries("CHF")
	chf.Merge([]domain.PricePoint{{Date: yesterday, Close: 1.12}})
	chf.FetchedAt = yesterday
	chf.HistFrom = floor

	src := &fakeSource{daily: map[string]DailyData{
		"CHFUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{
			{Date: yesterday, Close: 1.12},
			{Date: domain.Today(), Close: 1.15},
		}},
	}}
	fetched, err := RefreshFX(context.Background(), b, src, "CHF", false)
	if err != nil || !fetched {
		t.Fatalf("RefreshFX(stale CHF) = %v, %v; want true, nil", fetched, err)
	}
	if got, _, ok := chf.At(domain.Today()); !ok || got != 1.15 {
		t.Errorf("today CHF rate = %v (%v), want 1.15", got, ok)
	}
	if want := "DAILY CHFUSD=X " + yesterday.String(); !contains(src.calls, want) {
		t.Errorf("calls = %v, want incremental fetch %q", src.calls, want)
	}

	// Second call on the same day is a no-op.
	src.calls = nil
	fetched, err = RefreshFX(context.Background(), b, src, "CHF", false)
	if err != nil || fetched || len(src.calls) != 0 {
		t.Errorf("fresh RefreshFX = (%v, %v, calls=%v), want no-op", fetched, err, src.calls)
	}
}

// The rate is needed AT THE DATE the record carries, so a currency seen only
// on an old transaction must be fetched from before that transaction - and a
// series already fetched shallow must be deepened when an older record
// appears, exactly as a price series is (HistFrom).
func TestFXFetchFromBackfillsOlderRecords(t *testing.T) {
	b := bookWithTrade(t) // first transaction 2026-05-15
	old := mustDate("2019-03-04")
	b.Add(domain.Transaction{Date: old, Account: "pea", Asset: "cw8",
		Kind: domain.Fee, Amount: domain.Money{Amount: decimal.NewFromInt(10000), Currency: "JPY"}})

	s := &domain.PriceSeries{}
	s.Merge([]domain.PricePoint{{Date: mustDate("2026-06-01"), Close: 0.006}})
	s.HistFrom = mustDate("2026-05-08") // fetched before the old record was typed

	if got, want := fxFetchFrom(b, s), old.AddDays(-7); got != want {
		t.Errorf("fxFetchFrom = %s, want %s (a week before the oldest record)", got, want)
	}
	// Once deep enough, refreshes stay incremental.
	s.HistFrom = old.AddDays(-7)
	if got, want := fxFetchFrom(b, s), mustDate("2026-06-01"); got != want {
		t.Errorf("fxFetchFrom = %s, want the last close %s", got, want)
	}
}

// End to end: the pair of a transaction-only currency is fetched, deep enough
// to price that transaction, and the series remembers how deep it went.
func TestRefreshFetchesTransactionOnlyCurrency(t *testing.T) {
	b := bookWithTrade(t)
	b.Add(domain.Transaction{Date: mustDate("2026-05-20"), Account: "pea", Asset: "cw8",
		Kind: domain.Fee, Amount: domain.Money{Amount: decimal.NewFromInt(10000), Currency: "JPY"}})
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA":   {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 550}}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 1.1}}},
		"JPYUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 0.0064}}},
	}}
	sum := Refresh(context.Background(), b, src, false)
	if !slices.Contains(sum.Fetched, "fx JPY") {
		t.Fatalf("fetched = %v, expected the JPY pair", sum.Fetched)
	}
	if !strings.Contains(strings.Join(src.calls, "\n"), "DAILY JPYUSD=X 2026-05-08") {
		t.Errorf("calls = %v, expected JPY fetched from a week before the first record", src.calls)
	}
	if got := b.Market.FXSeries("JPY").HistFrom; got != mustDate("2026-05-08") {
		t.Errorf("JPY HistFrom = %s, want 2026-05-08", got)
	}
}

// TestSplitRatioFor: a restatement factor (cached close / re-served close) is
// matched against the usual share splits, and only against those - a currency
// redenomination or a class merge lands on no ratio and must claim none.
func TestSplitRatioFor(t *testing.T) {
	cases := []struct {
		factor float64
		label  string
		ok     bool
	}{
		{4, "4:1", true},
		{3.98, "4:1", true}, // a close rounded to the cent
		{2, "2:1", true},
		{10, "10:1", true},
		{1.5, "3:2", true},
		{0.1, "1:10", true},  // reverse split
		{0.5, "1:2", true},   // reverse split
		{6.55957, "", false}, // the franc/euro redenomination: no ratio
		{1.09, "", false},    // an unexplained restatement
		{0, "", false},
	}
	for _, tc := range cases {
		label, _, ok := splitRatioFor(tc.factor)
		if ok != tc.ok || label != tc.label {
			t.Errorf("splitRatioFor(%v) = %q,%v - want %q,%v", tc.factor, label, ok, tc.label, tc.ok)
		}
	}
}

// The canary of D40 says a history was restated; it must also say WHAT it
// looks like and what to do about it. A split moves the ledger quantity, and
// only a ledger record can move it back.
func TestRestatementNamesTheSplitAndTheCommands(t *testing.T) {
	b := bookWithTrade(t) // one buy of 10 CW8 on 2026-05-15
	var buy *domain.Transaction
	for _, tx := range b.Transactions {
		if tx.Kind == domain.Buy {
			buy = tx
		}
	}
	s := b.Market.Price("cw8")
	s.Merge([]domain.PricePoint{
		{Date: mustDate("2026-05-18"), Close: 404},
		{Date: mustDate("2026-05-19"), Close: 408},
	})
	s.HistFrom = mustDate("2016-05-15")
	s.FetchedAt = mustDate("2026-05-19")

	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": {Currency: domain.EUR, Closes: []domain.PricePoint{
			{Date: mustDate("2026-05-19"), Close: 102}, // 408 / 4
			{Date: mustDate("2026-05-20"), Close: 103},
		}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-20"), Close: 1.1}}},
	}}
	sum := Refresh(context.Background(), b, src, true)

	joined := strings.Join(sum.Warnings, "\n")
	for _, want := range []string{"4:1", "2026-05-19", "CW8.PA"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q do not name %q", joined, want)
		}
	}
	// The exact command, ready to paste: 10 shares become 40.
	want := "finador tx edit " + string(buy.ID) + " --qty 40"
	if !slices.ContainsFunc(sum.Actions, func(a string) bool { return strings.Contains(a, want) }) {
		t.Errorf("actions = %v, expected %q", sum.Actions, want)
	}
}

// A restatement that matches no split ratio must say so plainly rather than
// invent one, and must offer no command: nothing is known to be wrong with
// the quantities.
func TestRestatementWithoutARatioClaimsNothing(t *testing.T) {
	b := bookWithTrade(t)
	s := b.Market.Price("cw8")
	s.Merge([]domain.PricePoint{{Date: mustDate("2026-05-19"), Close: 408}})
	s.HistFrom = mustDate("2016-05-15")
	s.FetchedAt = mustDate("2026-05-19")

	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA": {Currency: domain.EUR, Closes: []domain.PricePoint{
			{Date: mustDate("2026-05-19"), Close: 374}, // -8.3%: no split ratio
			{Date: mustDate("2026-05-20"), Close: 376},
		}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-20"), Close: 1.1}}},
	}}
	sum := Refresh(context.Background(), b, src, true)
	joined := strings.Join(sum.Warnings, "\n")
	if !strings.Contains(joined, "restated") {
		t.Errorf("warnings = %v, expected the restatement to be named", sum.Warnings)
	}
	if strings.Contains(joined, ":1") || strings.Contains(joined, "split ratio") {
		t.Errorf("warnings = %v, expected no ratio to be claimed", sum.Warnings)
	}
	if len(sum.Actions) != 0 {
		t.Errorf("actions = %v, expected none", sum.Actions)
	}
}

// TestRefreshDropsAnotherInstrumentsQuotes: the asset's ticker and currency
// were edited (maybe on another device) after its series was fetched today.
// The old numbers belong to another instrument: they are dropped and fetched
// again, even though the series reads as fresh.
func TestRefreshDropsAnotherInstrumentsQuotes(t *testing.T) {
	b := bookWithTrade(t)
	cw8, _ := b.Asset("cw8")
	old := *cw8
	old.Ticker, old.Currency = "CW8.US", domain.USD
	b.Market.Prices = map[domain.AssetID]*domain.PriceSeries{"cw8": {
		Points:    []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 10}},
		FetchedAt: domain.Today(), Quote: old.QuoteKey(),
	}}
	src := &fakeSource{daily: map[string]DailyData{
		"CW8.PA":   {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 550}}},
		"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 1.1}}},
	}}
	Refresh(context.Background(), b, src, false)
	s := b.Market.Prices["cw8"]
	if c, _, _ := s.At(mustDate("2026-05-15")); c != 550 {
		t.Fatalf("close = %v, want 550: the other instrument's number survived", c)
	}
	if s.Quote != cw8.QuoteKey() {
		t.Fatalf("series not re-keyed: %q", s.Quote)
	}
}

type isinProxySource struct {
	fakeSource
}

func (p *isinProxySource) NowcastProxy(ref Ref) (Proxy, bool) {
	if ref.ISIN == "FR0010315770" {
		return Proxy{Symbol: "URTH", Currency: domain.USD}, true
	}
	return Proxy{}, false
}

func (p *isinProxySource) ProxyCloses(_ context.Context, _ Proxy, _ domain.Date) ([]domain.PricePoint, error) {
	return []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 150}}, nil
}

func (p *isinProxySource) OpenFactors(_ context.Context, _ Proxy, _ domain.Date) ([]domain.PricePoint, error) {
	return nil, nil
}

// A security declared with an ISIN and no ticker (as the web UI and Android
// allow) must still be fetched by Refresh, SpotRefresh and refreshProxies,
// using the ISIN as its label in summaries and warnings.
func TestRefreshSpotAndProxyCoverISINOnlySecurity(t *testing.T) {
	const isin = "FR0010315770"
	b := domain.NewBook()
	if err := b.AddAccount(&domain.Account{ID: "pea", Name: "PEA", Currency: domain.EUR}); err != nil {
		t.Fatal(err)
	}
	if err := b.AddAsset(&domain.Asset{
		ID: "fund", Kind: domain.Security, Name: "Fonds Euro", ISIN: isin, Currency: domain.EUR,
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.AddAsset(&domain.Asset{
		ID: "unquoted", Kind: domain.Security, Name: "Unlisted", Currency: domain.EUR,
	}); err != nil {
		t.Fatal(err)
	}

	src := &fakeSource{
		daily: map[string]DailyData{
			isin:       {Currency: domain.EUR, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 120}}},
			"EURUSD=X": {Currency: domain.USD, Closes: []domain.PricePoint{{Date: mustDate("2026-05-15"), Close: 1.1}}},
		},
		latest: map[string]Quote{
			isin:       {Price: 125, Time: time.Date(2026, 5, 16, 15, 0, 0, 0, time.UTC), Currency: domain.EUR, Live: true},
			"EURUSD=X": {Price: 1.11, Time: time.Date(2026, 5, 16, 15, 0, 0, 0, time.UTC), Currency: domain.USD, Live: true},
		},
	}

	sum := Refresh(context.Background(), b, src, false)
	if len(sum.Warnings) != 0 {
		t.Fatalf("refresh warnings: %v", sum.Warnings)
	}
	if !slices.Contains(sum.Fetched, isin) {
		t.Errorf("fetched = %v, want %q", sum.Fetched, isin)
	}
	if c, _, ok := b.Market.Price("fund").At(mustDate("2026-05-15")); !ok || c != 120 {
		t.Errorf("daily close = %v (%v), want 120", c, ok)
	}

	spot := SpotRefresh(context.Background(), b, src)
	if len(spot.Warnings) != 0 {
		t.Fatalf("spot warnings: %v", spot.Warnings)
	}
	if got := spot.Quotes["fund"].Price; got != 125 {
		t.Errorf("spot price = %v, want 125", got)
	}

	// Nowcast proxy discovery also runs for ISIN-only funds.
	psrc := &isinProxySource{fakeSource: *src}
	Refresh(context.Background(), b, psrc, true)
	if px := b.Market.Proxies["fund"]; px == nil || px.Symbol != "URTH" {
		t.Errorf("proxy = %+v, want URTH", px)
	}
}
