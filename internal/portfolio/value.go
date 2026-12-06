package portfolio

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"finador/internal/domain"
)

// FX converts an amount between currencies at a date.
type FX interface {
	Convert(amount float64, from, to domain.Currency, at domain.Date) (float64, error)
}

// Valuation is the value of a scope at a date, in one display currency.
// Line taxes are position-by-position (documented approximation); the total
// of All/Account scopes uses the exact envelope rule - TaxNote is set when
// the two visibly diverge.
type Valuation struct {
	Currency        domain.Currency
	Gross, Tax, Net float64
	Lines           []Line
	Stale           []string
	TaxNote         string
}

// Line is one row of a Valuation: a top-level group, an envelope (byAccount),
// an asset or a cash line, depending on the scope.
type Line struct {
	Label           string
	Gross, Tax, Net float64
}

const staleAfterDays = 5

// ValueOption adjusts a single valuation - nothing is ever persisted.
type ValueOption func(*valuer)

// WithLinesByAccount breaks lines down by envelope instead of group; an
// envelope line carries its positions AND its cash.
func WithLinesByAccount() ValueOption { return func(v *valuer) { v.byAccount = true } }

// PriceOverride forces one asset's price for a single valuation.
type PriceOverride struct {
	Price float64 // in the asset's quote currency
	// Kind is the one word the freshness note uses for this override
	// ("what-if"). Empty says nothing at all: the caller has already
	// labelled the price itself - an extended-hours print names its session
	// and its instant - and the valuation must not say it a second time.
	Kind string
	// Note, when set, IS the freshness note, verbatim: the caller owns the
	// whole sentence because it knows what the price is (an estimate names
	// the instant it was struck at and the proxy behind it). It takes
	// precedence over Kind.
	Note string
}

// WithPriceOverrides forces the price of given assets, in their quote
// currency - the throwaway hypotheses of « value --what-if vizr=280 », a
// pre/post-market print of « value --extended », or the nowcast of a fund
// nobody has priced today. For a property, the override replaces the whole
// estimate. Nothing is ever persisted (see ValueOption), which is precisely
// why a price that must not be stored is passed this way.
func WithPriceOverrides(p map[domain.AssetID]PriceOverride) ValueOption {
	return func(v *valuer) { v.overrides = p }
}

// note records an override's freshness note, unless the caller labels it.
func (v *valuer) noteOverride(name string, ov PriceOverride, ccy domain.Currency) {
	switch {
	case ov.Note != "":
		v.stale = append(v.stale, ov.Note)
	case ov.Kind != "":
		v.stale = append(v.stale, fmt.Sprintf("%s: %s at %s %s",
			ov.Kind, name, trimFloat(ov.Price), ccy))
	}
}

// Value prices a scope at a date, in the display currency ccy: security
// positions at the forward-filled market close, properties and unquoted
// holdings from their latest Statement, plus the declared cash of in-scope
// accounts - each with its estimated latent tax. It is the engine behind
// `finador value` and the web dashboard; it never writes anything.
func Value(b *domain.Book, scope Scope, at domain.Date, ccy domain.Currency, fx FX, opts ...ValueOption) (Valuation, error) {
	v := newValuer(b, fx, at, ccy)
	for _, o := range opts {
		o(v)
	}
	out := Valuation{Currency: ccy}

	lines := map[string]*Line{}
	var order []string
	add := func(label string, gross, tax float64) {
		l, ok := lines[label]
		if !ok {
			l = &Line{Label: label}
			lines[label] = l
			order = append(order, label)
		}
		l.Gross += gross
		l.Tax += tax
	}
	perAccount := map[domain.AccountID]float64{}

	label := func(acc *domain.Account, asset *domain.Asset) string {
		if v.byAccount {
			return acc.Name
		}
		return scope.lineLabel(acc, asset)
	}

	// 1. security positions
	for _, h := range holdings(b, v.ordered, at) {
		if h.Asset.Kind == domain.Property || !scope.hasAsset(h.Account, h.Asset) {
			continue // properties are statement-valued (section 2)
		}
		gross, err := v.positionValue(h)
		if err != nil {
			return out, err
		}
		tax, err := v.positionTax(h.Account, h.Asset, gross)
		if err != nil {
			return out, err
		}
		add(label(h.Account, h.Asset), gross, tax)
		perAccount[h.Account.ID] += gross
	}

	// 2. properties, statement-valued
	for _, p := range v.propertyPairs() {
		if !scope.hasAsset(p.account, p.asset) {
			continue
		}
		gross, err := v.statementValue(p.account.ID, p.asset)
		if err != nil {
			return out, err
		}
		tax, err := v.propertyTax(p.account, p.asset, gross)
		if err != nil {
			return out, err
		}
		add(label(p.account, p.asset), gross, tax)
		perAccount[p.account.ID] += gross
	}

	// 3. declared cash of the accounts in scope
	for _, acc := range b.Accounts {
		if !scope.hasCash(acc) {
			continue
		}
		gross, err := v.cashValue(acc)
		if err != nil {
			return out, err
		}
		if gross == 0 {
			continue
		}
		tax := 0.0
		if acc.Tax.Mode == domain.TaxOnValue {
			tax = gross * rate(acc.Tax)
		}
		add(label(acc, nil), gross, tax)
		perAccount[acc.ID] += gross
	}

	for _, label := range order {
		l := lines[label]
		l.Net = l.Gross - l.Tax
		out.Lines = append(out.Lines, *l)
		out.Gross += l.Gross
		out.Tax += l.Tax
	}
	// Whole envelopes: the exact total tax is the one from the envelope rule.
	// A narrowed scope is not one - it takes positions out of the value and
	// nothing out of the basis - so it keeps the per-position sum and says so.
	switch {
	case scope.wholeEnvelopes():
		exact := 0.0
		// Sorted, never map order: a float sum is not associative, so
		// iterating the map made the last digits of the total depend on the
		// run (see D46).
		for _, accID := range slices.Sorted(maps.Keys(perAccount)) {
			acc, err := b.Account(string(accID))
			if err != nil {
				continue
			}
			t, err := v.accountTax(acc, perAccount[accID])
			if err != nil {
				return out, err
			}
			exact += t
		}
		if d := exact - out.Tax; d > 0.01 || d < -0.01 {
			out.TaxNote = "total tax follows the per-account rule; the per-line breakdown is approximate"
		}
		out.Tax = exact
	case scope.Kind == All || scope.Kind == ByAccount:
		out.TaxNote = narrowedNote
	}
	out.Net = out.Gross - out.Tax
	out.Stale = dedupe(v.stale)
	return out, nil
}

// dedupe removes repeated notes (preserving first-seen order): an asset held in
// several accounts is valued once per position, so a single asset-level note
// - a what-if override, a stale-quote flag - would otherwise appear N times.
func dedupe(notes []string) []string {
	if len(notes) < 2 {
		return notes
	}
	seen := make(map[string]bool, len(notes))
	out := notes[:0]
	for _, n := range notes {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

type valuer struct {
	b         *domain.Book
	ordered   []*domain.Transaction
	fx        FX
	at        domain.Date
	ccy       domain.Currency
	stale     []string
	byAccount bool
	overrides map[domain.AssetID]PriceOverride
	// prices are the series the valuation reads (see Prices): the cached
	// ones, a lagged fund extended by its estimated days.
	prices    map[domain.AssetID]*domain.PriceSeries
	estimates map[domain.AssetID]Estimate
}

func newValuer(b *domain.Book, fx FX, at domain.Date, ccy domain.Currency) *valuer {
	v := &valuer{b: b, ordered: Sorted(b), fx: fx, at: at, ccy: ccy}
	v.prices, v.estimates = Prices(b, fx)
	return v
}

// estimateNote labels the asset's price at v.at when it is an estimate (see
// Prices), and is empty otherwise.
func (v *valuer) estimateNote(id domain.AssetID) string {
	e, ok := v.estimates[id]
	if !ok {
		return ""
	}
	close, on, ok := v.prices[id].At(v.at)
	if !ok || !e.estimated(on) {
		return ""
	}
	return e.Note(domain.PricePoint{Date: on, Close: close})
}

// trimFloat formats a float64 without trailing zeros.
func trimFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func rate(t domain.TaxRule) float64 { f, _ := t.Rate.Float64(); return f }
func toF(d decimal.Decimal) float64 { f, _ := d.Float64(); return f }

// describeTx names one ledger record in an error or a warning: what it is,
// when, on which asset, in which envelope, and its id so `finador tx` reaches
// it. A missing rate is reported against the record that needs it, never
// against a bare currency pair.
func describeTx(b *domain.Book, t *domain.Transaction) string {
	parts := []string{}
	if t.Asset != "" {
		if a, err := b.Asset(string(t.Asset)); err == nil {
			parts = append(parts, a.Name)
		}
	}
	if acc, err := b.Account(string(t.Account)); err == nil {
		parts = append(parts, acc.Name)
	}
	parts = append(parts, "tx "+string(t.ID))
	return fmt.Sprintf("%s %s on %s (%s)", t.Kind, t.Amount, t.Date, strings.Join(parts, ", "))
}

// convTx converts a record's amount at the record's own date, naming the
// record when no rate covers it: a total that quietly drops a line - the
// basis understated, the latent tax overstated - is worse than no total.
func (v *valuer) convTx(t *domain.Transaction, to domain.Currency) (float64, error) {
	f, err := v.fx.Convert(toF(t.Amount.Amount), t.Amount.Currency, to, t.Date)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", describeTx(v.b, t), err)
	}
	return f, nil
}

// convNamed converts an amount that belongs to a holding or an envelope
// rather than to one record, naming it the same way.
func (v *valuer) convNamed(amount float64, from, to domain.Currency, at domain.Date, name string) (float64, error) {
	f, err := v.fx.Convert(amount, from, to, at)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return f, nil
}

// positionValue: market close if a series exists, else the last statement of
// the (account, asset) pair - a NAV observation, scaled per share when the
// quantity changed since - else the position's cost basis (a bought position
// is never worth 0 just because nothing observed it yet, or the buy itself
// would read as a loss). Each fallback is flagged.
func (v *valuer) positionValue(h Holding) (float64, error) {
	if ov, ok := v.overrides[h.Asset.ID]; ok {
		v.noteOverride(h.Asset.Name, ov, h.Asset.Currency)
		return v.convNamed(toF(h.Qty)*ov.Price, h.Asset.Currency, v.ccy, v.at, h.Asset.Name)
	}
	if close, cdate, ok := v.prices[h.Asset.ID].At(v.at); ok {
		if note := v.estimateNote(h.Asset.ID); note != "" {
			v.stale = append(v.stale, note)
		}
		if cdate.AddDays(staleAfterDays).Before(v.at) {
			v.stale = append(v.stale, fmt.Sprintf("%s: last quote on %s", h.Asset.Name, cdate))
		}
		return v.convNamed(toF(h.Qty)*close, h.Asset.Currency, v.ccy, v.at, h.Asset.Name)
	}
	if tx, ok := v.lastStatement(h.Account.ID, h.Asset.ID); ok {
		v.stale = append(v.stale, fmt.Sprintf("%s: valued from its %s statement", h.Asset.Name, tx.Date))
		total, err := v.convNamed(toF(tx.Amount.Amount), tx.Amount.Currency, v.ccy, v.at, describeTx(v.b, tx))
		if err != nil {
			return 0, err
		}
		if qAt := Quantity(v.b, h.Account.ID, h.Asset.ID, tx.Date); qAt.IsPositive() {
			total = total / toF(qAt) * toF(h.Qty)
		}
		return total, nil
	}
	basis, err := v.positionBasis(h.Account.ID, h.Asset.ID)
	if err != nil {
		return 0, err
	}
	if basis > 0 {
		v.stale = append(v.stale, fmt.Sprintf("%s: no quote nor statement - valued at cost", h.Asset.Name))
		return basis, nil
	}
	v.stale = append(v.stale, fmt.Sprintf("%s: no quote nor statement - counted as 0", h.Asset.Name))
	return 0, nil
}

func (v *valuer) statementValue(acc domain.AccountID, asset *domain.Asset) (float64, error) {
	if ov, ok := v.overrides[asset.ID]; ok {
		v.noteOverride(asset.Name, ov, asset.Currency)
		return v.convNamed(ov.Price, asset.Currency, v.ccy, v.at, asset.Name)
	}
	tx, ok := v.lastStatement(acc, asset.ID)
	if !ok {
		basis, bought, err := v.propertyBasis(acc, asset.ID)
		if bought && err == nil {
			v.stale = append(v.stale, asset.Name+": valued at acquisition cost until its first estimate")
		}
		return basis, err
	}
	return v.convNamed(toF(tx.Amount.Amount), tx.Amount.Currency, v.ccy, v.at, describeTx(v.b, tx))
}

func (v *valuer) lastStatement(acc domain.AccountID, asset domain.AssetID) (*domain.Transaction, bool) {
	var last *domain.Transaction
	for _, t := range v.ordered {
		if v.at.Before(t.Date) || t.Kind != domain.Statement || t.Account != acc || t.Asset != asset {
			continue
		}
		last = t
	}
	return last, last != nil
}

func (v *valuer) firstStatement(acc domain.AccountID, asset domain.AssetID) (*domain.Transaction, bool) {
	for _, t := range v.ordered {
		if v.at.Before(t.Date) {
			break
		}
		if t.Kind == domain.Statement && t.Account == acc && t.Asset == asset {
			return t, true
		}
	}
	return nil, false
}

// positionTax: per-position rule - TaxOnValue: value × rate; TaxOnGains:
// max(0, value − average-cost basis, flows converted at their date) × rate.
func (v *valuer) positionTax(acc *domain.Account, asset *domain.Asset, gross float64) (float64, error) {
	switch acc.Tax.Mode {
	case domain.TaxOnValue:
		return gross * rate(acc.Tax), nil
	case domain.TaxOnGains:
		basis, err := v.positionBasis(acc.ID, asset.ID)
		if err != nil {
			return 0, err
		}
		return max(0, gross-basis) * rate(acc.Tax), nil
	}
	return 0, nil
}

// positionBasis replays the pair's trades as average cost, in display currency.
func (v *valuer) positionBasis(acc domain.AccountID, asset domain.AssetID) (float64, error) {
	var qty, basis float64
	for _, t := range v.ordered {
		if v.at.Before(t.Date) || t.Account != acc || t.Asset != asset {
			continue
		}
		switch t.Kind {
		case domain.Buy:
			amt, err := v.convTx(t, v.ccy)
			if err != nil {
				return 0, err
			}
			basis += amt
			qty += toF(t.Quantity)
		case domain.Sell:
			if qty <= 0 {
				continue
			}
			sold := min(toF(t.Quantity), qty)
			basis -= basis * sold / qty
			qty -= sold
		}
	}
	return basis, nil
}

// propertyBasis uses the paid acquisition when it is recorded by the first
// estimate. Otherwise the first estimate is the property's opening basis.
// booked reports whether the envelope's trade flows already include it.
func (v *valuer) propertyBasis(acc domain.AccountID, asset domain.AssetID) (basis float64, booked bool, err error) {
	cutoff := v.at
	first, hasStatement := v.firstStatement(acc, asset)
	if hasStatement {
		cutoff = first.Date
	}
	for _, t := range v.ordered {
		if cutoff.Before(t.Date) {
			break
		}
		if t.Account != acc || t.Asset != asset || (t.Kind != domain.Buy && t.Kind != domain.Sell) {
			continue
		}
		amount, err := v.convTx(t, v.ccy)
		if err != nil {
			return 0, false, err
		}
		if t.Kind == domain.Buy {
			booked = booked || t.Amount.Amount.IsPositive()
			basis += amount
		} else {
			basis -= amount
		}
	}
	if booked {
		return max(0, basis), true, nil
	}
	if !hasStatement {
		return 0, false, nil
	}
	basis, err = v.convTx(first, v.ccy)
	return basis, false, err
}

// propertyTax applies the account rule to the declared property value.
func (v *valuer) propertyTax(acc *domain.Account, asset *domain.Asset, gross float64) (float64, error) {
	switch acc.Tax.Mode {
	case domain.TaxOnValue:
		return gross * rate(acc.Tax), nil
	case domain.TaxOnGains:
		basis, _, err := v.propertyBasis(acc.ID, asset.ID)
		if err != nil {
			return 0, err
		}
		return max(0, gross-basis) * rate(acc.Tax), nil
	}
	return 0, nil
}

// accountTax: the exact envelope rule. TaxOnGains basis: buys − sells + fees,
// plus the declared cash (which is counted in gross and is never a gain).
func (v *valuer) accountTax(acc *domain.Account, gross float64) (float64, error) {
	switch acc.Tax.Mode {
	case domain.TaxOnValue:
		return gross * rate(acc.Tax), nil
	case domain.TaxOnGains:
		basis, err := v.accountBasis(acc)
		if err != nil {
			return 0, err
		}
		return max(0, gross-basis) * rate(acc.Tax), nil
	}
	return 0, nil
}

// propertyClosed reports whether a property's latest estimate at v.at is zero,
// meaning the position was closed and contributes no basis to its envelope.
func (v *valuer) propertyClosed(acc domain.AccountID, asset domain.AssetID) bool {
	if asset == "" {
		return false
	}
	a, err := v.b.Asset(string(asset))
	if err != nil || a.Kind != domain.Property {
		return false
	}
	last, ok := v.lastStatement(acc, asset)
	return ok && last.Amount.Amount.IsZero()
}

func (v *valuer) accountBasis(acc *domain.Account) (float64, error) {
	closed := map[domain.AssetID]bool{}
	basis := 0.0
	for _, t := range v.ordered {
		if v.at.Before(t.Date) || t.Account != acc.ID {
			continue
		}
		sign := 0.0
		switch t.Kind {
		case domain.Buy, domain.Fee:
			sign = 1
		case domain.Sell:
			sign = -1
		default:
			continue
		}
		if t.Asset != "" {
			isClosed, seen := closed[t.Asset]
			if !seen {
				isClosed = v.propertyClosed(acc.ID, t.Asset)
				closed[t.Asset] = isClosed
			}
			if isClosed {
				continue
			}
		}
		amt, err := v.convTx(t, v.ccy)
		if err != nil {
			return 0, err
		}
		basis += sign * amt
	}
	// The declared cash is counted in the gross value, so it belongs to the
	// basis too: the taxable gain then reduces to the positions' latent gain.
	cash, err := v.cashValue(acc)
	if err != nil {
		return 0, err
	}
	basis += cash
	// Only an open property adopted through its estimate still needs a basis
	// here. An explicit acquisition was included among the trades above, and a
	// property closed at zero contributes no basis at all (D61).
	for _, p := range v.propertyPairs() {
		if p.account.ID != acc.ID {
			continue
		}
		isClosed, seen := closed[p.asset.ID]
		if !seen {
			isClosed = v.propertyClosed(acc.ID, p.asset.ID)
			closed[p.asset.ID] = isClosed
		}
		if isClosed {
			continue
		}
		opening, booked, err := v.propertyBasis(acc.ID, p.asset.ID)
		if err != nil {
			return 0, err
		}
		if !booked {
			basis += opening
		}
	}
	// Negative basis (withdrawals > contributions): clamped to 0 - a v1
	// approximation; real taxation handles over-withdrawals proportionally.
	return max(0, basis), nil
}

// cashValue starts with the latest closing cash statement and applies only
// later flows. Superseded balances need no historical exchange rate.
func (v *valuer) cashValue(acc *domain.Account) (float64, error) {
	var balance float64
	var anchor domain.Date
	if last, ok := v.lastStatement(acc.ID, ""); ok {
		amount, err := v.convTx(last, acc.Currency)
		if err != nil {
			return 0, err
		}
		balance, anchor = amount, last.Date
	}
	for _, t := range v.ordered {
		if v.at.Before(t.Date) || t.Account != acc.ID {
			continue
		}
		if !anchor.IsZero() && !anchor.Before(t.Date) {
			continue // already included in the anchor statement
		}
		sign := 0.0
		switch t.Kind {
		case domain.Deposit:
			sign = 1
		case domain.Withdraw:
			sign = -1
		default:
			continue
		}
		amt, err := v.convTx(t, acc.Currency)
		if err != nil {
			return 0, err
		}
		balance += sign * amt
	}
	if balance == 0 {
		return 0, nil
	}
	return v.convNamed(balance, acc.Currency, v.ccy, v.at, acc.Name+" cash")
}

// manualDividendPairs lists the (account, asset) pairs carrying at least one
// manual Dividend record: their coupons are the ledger's, so the automatic
// ones are switched off - for that envelope only, since the same fund held
// elsewhere still collects its own.
func manualDividendPairs(b *domain.Book) map[pairKey]bool {
	out := map[pairKey]bool{}
	for _, t := range b.Transactions {
		if t.Kind == domain.Dividend && t.Asset != "" {
			out[pairKey{t.Account, t.Asset}] = true
		}
	}
	return out
}

type pair struct {
	account *domain.Account
	asset   *domain.Asset
}

// propertyPairs lists properties acquired or declared by the valuation date.
func (v *valuer) propertyPairs() []pair {
	type key struct {
		acc   domain.AccountID
		asset domain.AssetID
	}
	seen := map[key]bool{}
	var out []pair
	for _, t := range v.ordered {
		if v.at.Before(t.Date) || (t.Kind != domain.Statement && t.Kind != domain.Buy) || t.Asset == "" {
			continue
		}
		k := key{t.Account, t.Asset}
		if seen[k] {
			continue
		}
		seen[k] = true
		acc, errA := v.b.Account(string(t.Account))
		asset, errB := v.b.Asset(string(t.Asset))
		if errA != nil || errB != nil || asset.Kind != domain.Property {
			continue
		}
		out = append(out, pair{acc, asset})
	}
	return out
}
