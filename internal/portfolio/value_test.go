package portfolio

import (
	"errors"
	"strings"
	"testing"

	"finador/internal/domain"
)

// identityFX converts 1:1 between identical currencies and fails otherwise,
// unless a fixed rate is provided for a pair.
type fxStub struct{ rates map[string]float64 } // "EUR→USD" → 1.10

func (f fxStub) Convert(amount float64, from, to domain.Currency, _ domain.Date) (float64, error) {
	if from == to {
		return amount, nil
	}
	if r, ok := f.rates[string(from)+"→"+string(to)]; ok {
		return amount * r, nil
	}
	return 0, errors.New("taux absent: " + string(from) + "→" + string(to))
}

func approx(t *testing.T, what string, got, want float64) {
	t.Helper()
	if d := got - want; d > 0.005 || d < -0.005 {
		t.Errorf("%s = %.4f, attendu %.4f", what, got, want)
	}
}

// rich fixture: PEA (gains:17.2%, cash tracked), CTO (gains:30%, cash not
// tracked), Immo (gains:30%) with a property having two statements.
func valuationBook(t *testing.T) *domain.Book {
	t.Helper()
	b := sampleBook(t) // from replay_test.go: pea/cto/livret + cw8 + trades
	pea, _ := b.Account("pea")
	pea.Tax, _ = domain.ParseTaxRule("gains:17.2%")
	cto, _ := b.Account("cto")
	cto.Tax, _ = domain.ParseTaxRule("gains:30%")
	if err := b.AddAccount(&domain.Account{ID: "immo", Name: "Immo", Currency: domain.EUR}); err != nil {
		t.Fatal(err)
	}
	immo, _ := b.Account("immo")
	immo.Tax, _ = domain.ParseTaxRule("gains:30%")
	if err := b.AddAsset(&domain.Asset{ID: "maison", Kind: domain.Property,
		Name: "Maison à Rénover", Currency: domain.EUR, Group: "immo"}); err != nil {
		t.Fatal(err)
	}
	b.Add(domain.Transaction{Date: mustDate("2026-01-01"), Account: "immo", Asset: "maison",
		Kind: domain.Statement, Amount: eur("400000")})
	b.Add(domain.Transaction{Date: mustDate("2026-06-01"), Account: "immo", Asset: "maison",
		Kind: domain.Statement, Amount: eur("450000")})
	// cw8 price series: close 560 on June 5
	b.Market.Price("cw8").Merge([]domain.PricePoint{
		{Date: mustDate("2026-03-20"), Close: 540},
		{Date: mustDate("2026-06-05"), Close: 560},
	})
	return b
}

func scopeOf(t *testing.T, b *domain.Book, ref string) Scope {
	t.Helper()
	s, err := ParseScope(b, ref)
	if err != nil {
		t.Fatalf("ParseScope(%q): %v", ref, err)
	}
	return s
}

func TestValueAll(t *testing.T) {
	b := valuationBook(t)
	at := mustDate("2026-06-05")
	v, err := Value(b, scopeOf(t, b, ""), at, domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	// PEA: 12 × 560 = 6720; declared cash = the 10000 deposit, untouched by the trades
	// CTO: 2 × 560 = 1120; no cash declared
	// Livret: statement 12000; Maison: statement 450000
	approx(t, "gross", v.Gross, 6720+10000+1120+12000+450000)
	// exact tax per envelope; the declared cash sits on both sides of
	// gross − basis, so only the positions' latent gain is taxed:
	// PEA gains:17.2% basis (5000+2750−1800)+10000 = 15950, value 16720 → 770 × 0.172 = 132.44
	// CTO gains:30% basis 1100 (buys−sells), value 1120 → 20 × 0.30 = 6
	// Livret none → 0; Immo gains:30% basis 400000, value 450000 → 15000
	approx(t, "tax", v.Tax, 132.44+6+15000)
	approx(t, "net", v.Net, v.Gross-v.Tax)
	if v.TaxNote == "" {
		t.Error("TaxNote attendue (ventilation approximative ≠ enveloppe)")
	}
	// lines by top-level group + cash
	labels := map[string]bool{}
	for _, l := range v.Lines {
		labels[l.Label] = true
	}
	for _, want := range []string{"actions", "immo", "cash"} {
		if !labels[want] {
			t.Errorf("ligne %q absente (%v)", want, v.Lines)
		}
	}
}

func TestValueGroupScope(t *testing.T) {
	b := valuationBook(t)
	at := mustDate("2026-06-05")
	v, err := Value(b, scopeOf(t, b, "ACTIONS"), at, domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross", v.Gross, 6720+1120)
	// tax position by position:
	// PEA: average cost = 7750 − 7750×3/15 = 6200; gain 520 × 0.172 = 89.44
	// CTO: average cost 1100; gain 20 × 0.30 = 6
	approx(t, "tax", v.Tax, 89.44+6)
}

func TestValueAccountAndAssetScopes(t *testing.T) {
	b := valuationBook(t)
	at := mustDate("2026-06-05")
	v, err := Value(b, scopeOf(t, b, "PEA"), at, domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross pea", v.Gross, 6720+10000)
	approx(t, "tax pea", v.Tax, 132.44) // exact envelope

	v, err = Value(b, scopeOf(t, b, "cw8"), at, domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross cw8", v.Gross, 6720+1120)
	if len(v.Lines) != 2 { // one line per envelope
		t.Errorf("lines = %+v", v.Lines)
	}
}

func TestValueAtEarlierDate(t *testing.T) {
	b := valuationBook(t)
	// on March 21: forward-filled close 540 from March 20, house at first statement
	v, err := Value(b, scopeOf(t, b, ""), mustDate("2026-03-21"), domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	// PEA 12×540=6480, declared cash 10000; CTO 2×540=1080; livret 12000; house 400000
	approx(t, "gross", v.Gross, 6480+10000+1080+12000+400000)
}

func TestValueOtherCurrency(t *testing.T) {
	b := valuationBook(t)
	fx := fxStub{rates: map[string]float64{"EUR→USD": 1.10}}
	v, err := Value(b, scopeOf(t, b, "PEA"), mustDate("2026-06-05"), domain.USD, fx)
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross usd", v.Gross, (6720+10000)*1.10)
}

func TestValueStaleMarkers(t *testing.T) {
	b := valuationBook(t)
	// on March 30, last close from March 20 → > 5 days → stale
	v, err := Value(b, scopeOf(t, b, "cw8"), mustDate("2026-03-30"), domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Stale) == 0 || !strings.Contains(v.Stale[0], "2026-03-20") {
		t.Errorf("stale = %v", v.Stale)
	}
}

// Income never lands on the declared cash: a dividend, automatic or manual,
// leaves the pocket (it is a negative flow in the series) and the valuation
// is exactly the positions plus what was declared.
func TestDividendsNeverTouchDeclaredCash(t *testing.T) {
	b := valuationBook(t)
	b.Market.Dividends = map[domain.AssetID][]domain.DividendEvent{
		"cw8": {{ExDate: mustDate("2026-03-01"), Amount: 2}},
	}
	at := mustDate("2026-06-05")
	v, err := Value(b, scopeOf(t, b, "PEA"), at, domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross avec dividende Yahoo", v.Gross, 6720+10000)

	b.Add(domain.Transaction{Date: mustDate("2026-03-02"), Account: "pea", Asset: "cw8",
		Kind: domain.Dividend, Amount: eur("25")})
	v, err = Value(b, scopeOf(t, b, "PEA"), at, domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross avec dividende manuel", v.Gross, 6720+10000)
}

func TestPropertyWithBuyNotDoubleCounted(t *testing.T) {
	b := valuationBook(t)
	// a buy recorded on the property (notary fees, etc.) must not make it
	// count twice: it stays valued by its statements
	b.Add(domain.Transaction{Date: mustDate("2026-01-01"), Account: "immo", Asset: "maison",
		Kind: domain.Buy, Quantity: dec("1"), Amount: eur("400000")})
	v, err := Value(b, scopeOf(t, b, "Immo"), mustDate("2026-06-05"), domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross immo", v.Gross, 450000)
}

// The declared cash cancels out of gross − basis, so the taxable gain is the
// positions' latent gain whatever the cash does - even when an over-withdrawal
// drives the balance negative.
//
//	Cash = 10000 − 15000 = −5000; cw8 PEA = 12 × 560 = 6720
//	Gross = 6720 − 5000 = 1720; basis = (5000+2750−1800) − 5000 = 950
//	Gain = 1720 − 950 = 770 → tax = 770 × 0.172 = 132.44, as without the withdrawal
func TestEnvelopeGainIgnoresDeclaredCash(t *testing.T) {
	b := valuationBook(t)
	b.Add(domain.Transaction{Date: mustDate("2026-04-01"), Account: "pea",
		Kind: domain.Withdraw, Amount: eur("15000")})
	v, err := Value(b, scopeOf(t, b, "PEA"), mustDate("2026-06-05"), domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, "gross", v.Gross, 1720)
	approx(t, "tax", v.Tax, 132.44)
}

// A negative basis (an envelope emptied of more cash than it ever held, with
// no position left) stays clamped at zero rather than taxing a loss.
func TestNegativeEnvelopeBasisClamped(t *testing.T) {
	b := valuationBook(t)
	b.Add(domain.Transaction{Date: mustDate("2026-04-01"), Account: "pea", Asset: "cw8",
		Kind: domain.Sell, Quantity: dec("12"), Amount: eur("6600")})
	b.Add(domain.Transaction{Date: mustDate("2026-04-02"), Account: "pea",
		Kind: domain.Withdraw, Amount: eur("15000")})
	v, err := Value(b, scopeOf(t, b, "PEA"), mustDate("2026-06-05"), domain.EUR, fxStub{})
	if err != nil {
		t.Fatal(err)
	}
	// basis = (5000+2750−1800−6600) + (10000−15000) = −5650 → clamped to 0,
	// gross = −5000 → gain negative → no tax
	approx(t, "gross", v.Gross, -5000)
	approx(t, "tax", v.Tax, 0)
}

func TestValueLinesByAccount(t *testing.T) {
	b := valuationBook(t)
	v, err := Value(b, scopeOf(t, b, ""), mustDate("2026-06-05"), domain.EUR, fxStub{},
		WithLinesByAccount())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, l := range v.Lines {
		got[l.Label] = l.Gross
	}
	// PEA = positions (6720) + declared cash (10000) on a single envelope line
	approx(t, "ligne PEA", got["PEA"], 6720+10000)
	approx(t, "ligne CTO", got["CTO"], 1120)
	approx(t, "ligne Livret", got["Livret"], 12000)
	approx(t, "ligne Immo", got["Immo"], 450000)
	// the total does not change with the breakdown
	approx(t, "gross", v.Gross, 479840)
}

func TestValueWhatIf(t *testing.T) {
	b := valuationBook(t)
	at := mustDate("2026-06-05")
	// what-if: cw8 at 600 (instead of the 560 quote) and house at 500000
	v, err := Value(b, scopeOf(t, b, ""), at, domain.EUR, fxStub{},
		WithPriceOverrides(map[domain.AssetID]PriceOverride{"cw8": {Price: 600, Kind: "what-if"}, "maison": {Price: 500000, Kind: "what-if"}}))
	if err != nil {
		t.Fatal(err)
	}
	// 14 cw8 shares (12 pea + 2 cto) × 600; house 500000; the rest unchanged
	approx(t, "gross hypothétique", v.Gross, 14*600+10000+12000+500000)
	// the what-if marker is present
	found := false
	for _, s := range v.Stale {
		if strings.Contains(s, "what-if") {
			found = true
		}
	}
	if !found {
		t.Errorf("what-if marker absent: %v", v.Stale)
	}
}

func TestParseScopeOrderAndErrors(t *testing.T) {
	b := valuationBook(t)
	for ref, kind := range map[string]ScopeKind{
		"": All, "actions": ByGroup, "actions/monde": ByGroup,
		"PEA": ByAccount, "cw8": ByAsset, "CW8.PA": ByAsset,
	} {
		s, err := ParseScope(b, ref)
		if err != nil || s.Kind != kind {
			t.Errorf("ParseScope(%q) = %v kind=%v err=%v", ref, s, s.Kind, err)
		}
	}
	if _, err := ParseScope(b, "inconnu"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("ParseScope(inconnu): %v", err)
	}
}

// An asset held in several accounts is valued once per position, so an
// asset-level note (here a what-if override) must not be repeated.
func TestValueWhatIfNoteDeduped(t *testing.T) {
	b := valuationBook(t) // cw8 held in both pea (12) and cto (2)
	v, err := Value(b, scopeOf(t, b, ""), mustDate("2026-06-05"), domain.EUR, fxStub{},
		WithPriceOverrides(map[domain.AssetID]PriceOverride{"cw8": {Price: 600, Kind: "what-if"}}))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range v.Stale {
		if strings.Contains(s, "what-if") && strings.Contains(s, "CW8") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("what-if note appeared %d times, want 1:\n%v", n, v.Stale)
	}
}

func TestPropertyPurchaseAndFirstEstimateCountOnce(t *testing.T) {
	b := domain.NewBook()
	acc := addAccount(t, b, "Envelope", domain.EUR)
	acc.Tax, _ = domain.ParseTaxRule("gains:20%")
	asset := &domain.Asset{ID: "property", Kind: domain.Property, Name: "House", Currency: domain.EUR}
	if err := b.AddAsset(asset); err != nil {
		t.Fatal(err)
	}
	first := mustDate("2026-03-02")
	last := first.AddDays(1)
	b.Add(domain.Transaction{Date: first, Account: acc.ID, Asset: asset.ID, Kind: domain.Statement, Amount: eur("100")})
	b.Add(domain.Transaction{Date: first.AddDays(-1), Account: acc.ID, Asset: asset.ID, Kind: domain.Buy, Quantity: dec("1"), Amount: eur("90")})
	b.Add(domain.Transaction{Date: last, Account: acc.ID, Asset: asset.ID, Kind: domain.Statement, Amount: eur("150")})
	for _, scope := range []Scope{AccountScope(acc), AssetScope(asset)} {
		before, err := Value(b, scope, first.AddDays(-1), domain.EUR, fxStub{})
		if err != nil {
			t.Fatal(err)
		}
		approx(t, "property at paid cost before first estimate", before.Gross, 90)
		v, err := Value(b, scope, last, domain.EUR, fxStub{})
		if err != nil {
			t.Fatal(err)
		}
		approx(t, "tax from paid cost", v.Tax, 12)
		res, err := Series(b, scope, first.AddDays(-2), last, domain.EUR, fxStub{})
		if err != nil {
			t.Fatal(err)
		}
		approx(t, "series net", res.Points[len(res.Points)-1].Net, 138)
		approx(t, "series value on purchase", res.Points[1].Gross, 90)
		if len(res.Flows) != 3 || res.Flows[0].Date != first.AddDays(-1) || res.Flows[0].Amount != 90 {
			t.Errorf("missing purchase contribution: %v", res.Flows)
		}
		totalFlow := 0.0
		for _, f := range res.Flows {
			totalFlow += f.Amount
		}
		approx(t, "capital introduced by the property declarations", totalFlow, 150)
	}
}

func TestClosedPropertyContributesNoEnvelopeBasis(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*domain.Book, domain.AccountID, domain.AssetID)
	}{
		{
			name: "adopted property closed at zero",
			setup: func(b *domain.Book, acc domain.AccountID, closed domain.AssetID) {
				b.Add(domain.Transaction{Date: mustDate("2025-02-12"), Account: acc, Asset: closed, Kind: domain.Statement, Amount: eur("280000")})
				b.Add(domain.Transaction{Date: mustDate("2026-06-01"), Account: acc, Asset: closed, Kind: domain.Statement, Amount: eur("350000")})
				b.Add(domain.Transaction{Date: mustDate("2026-09-15"), Account: acc, Asset: closed, Kind: domain.Statement, Amount: eur("0")})
			},
		},
		{
			name: "bought property with fee closed at zero",
			setup: func(b *domain.Book, acc domain.AccountID, closed domain.AssetID) {
				b.Add(domain.Transaction{Date: mustDate("2025-02-12"), Account: acc, Asset: closed, Kind: domain.Buy, Quantity: dec("1"), Amount: eur("270000")})
				b.Add(domain.Transaction{Date: mustDate("2025-02-12"), Account: acc, Asset: closed, Kind: domain.Fee, Amount: eur("10000")})
				b.Add(domain.Transaction{Date: mustDate("2026-09-15"), Account: acc, Asset: closed, Kind: domain.Statement, Amount: eur("0")})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := domain.NewBook()
			acc := addAccount(t, b, "Patrimoine immo", domain.EUR)
			acc.Tax, _ = domain.ParseTaxRule("gains:36.2%")
			closed := &domain.Asset{ID: "closed", Kind: domain.Property, Name: "Maison A", Currency: domain.EUR, Group: "immo"}
			open := &domain.Asset{ID: "open", Kind: domain.Property, Name: "Appart B", Currency: domain.EUR, Group: "immo"}
			for _, a := range []*domain.Asset{closed, open} {
				if err := b.AddAsset(a); err != nil {
					t.Fatal(err)
				}
			}
			tc.setup(b, acc.ID, closed.ID)
			b.Add(domain.Transaction{Date: mustDate("2025-02-12"), Account: acc.ID, Asset: open.ID, Kind: domain.Statement, Amount: eur("200000")})
			b.Add(domain.Transaction{Date: mustDate("2026-10-01"), Account: acc.ID, Asset: open.ID, Kind: domain.Statement, Amount: eur("300000")})

			at := mustDate("2026-10-01")
			for _, sc := range []Scope{{Kind: All}, AccountScope(acc)} {
				v, err := Value(b, sc, at, domain.EUR, fxStub{})
				if err != nil {
					t.Fatal(err)
				}
				approx(t, "gross", v.Gross, 300000)
				approx(t, "tax on remaining +100k gain", v.Tax, 36200)
				approx(t, "net", v.Net, 263800)

				res, err := Series(b, sc, mustDate("2025-02-12"), at, domain.EUR, fxStub{})
				if err != nil {
					t.Fatal(err)
				}
				last := res.Points[len(res.Points)-1]
				approx(t, "series gross", last.Gross, v.Gross)
				approx(t, "series net", last.Net, v.Net)
			}
		})
	}
}
