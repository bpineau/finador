package portfolio

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"finador/internal/domain"
)

const sampleCSV = `date,kind,account,asset,quantity,price,amount,currency,group,note
2026-01-15,buy,PEA Zephyr,CW8.PA,10,550,,EUR,actions/monde,premier achat
2026-01-20,deposit,PEA Zephyr,,,,5000,EUR,,
2026-02-01,statement,Livret A,,,,12000,EUR,,
`

// addAccount is a test helper that pre-declares an account.
func addAccount(t *testing.T, b *domain.Book, name string, ccy domain.Currency) *domain.Account {
	t.Helper()
	acc := &domain.Account{ID: domain.AccountID(domain.Slugify(name)), Name: name, Currency: ccy}
	if err := b.AddAccount(acc); err != nil {
		t.Fatalf("addAccount %q: %v", name, err)
	}
	return acc
}

func TestImportCSV(t *testing.T) {
	b := domain.NewBook()
	// Accounts must now be declared before import.
	addAccount(t, b, "PEA Zephyr", domain.EUR)
	addAccount(t, b, "Livret A", domain.EUR)

	added, skipped, err := ImportCSV(b, strings.NewReader(sampleCSV))
	if err != nil {
		t.Fatal(err)
	}
	if added != 3 || skipped != 0 {
		t.Fatalf("added=%d skipped=%d", added, skipped)
	}
	// accounts and asset created on the fly
	if _, err := b.Account("pea-zephyr"); err != nil {
		t.Error(err)
	}
	if _, err := b.Account("Livret A"); err != nil {
		t.Error(err)
	}
	asset, err := b.Asset("CW8.PA")
	if err != nil {
		t.Fatal(err)
	}
	if asset.Group != "actions/monde" {
		t.Errorf("group = %q", asset.Group)
	}
	// unit price × quantity → total amount
	if got := b.Transactions[0].Amount.Amount.String(); got != "5500" {
		t.Errorf("amount = %s", got)
	}
}

func TestImportCSVIdempotent(t *testing.T) {
	b := domain.NewBook()
	addAccount(t, b, "PEA Zephyr", domain.EUR)
	addAccount(t, b, "Livret A", domain.EUR)

	if _, _, err := ImportCSV(b, strings.NewReader(sampleCSV)); err != nil {
		t.Fatal(err)
	}
	added, skipped, err := ImportCSV(b, strings.NewReader(sampleCSV))
	if err != nil || added != 0 || skipped != 3 {
		t.Fatalf("ré-import: added=%d skipped=%d err=%v", added, skipped, err)
	}
}

func TestImportCSVBadLine(t *testing.T) {
	b := domain.NewBook()
	addAccount(t, b, "X", domain.EUR)
	bad := "date,kind,account,amount,currency\n2026-13-45,buy,X,100,EUR\n"
	if _, _, err := ImportCSV(b, strings.NewReader(bad)); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v", err)
	}
}

func TestImportCSVUnknownAccount(t *testing.T) {
	b := domain.NewBook()
	// No accounts pre-declared: import must fail with actionable error.
	csv := "date,kind,account,amount,currency\n2026-01-15,deposit,Mystery Bank,100,EUR\n"
	_, _, err := ImportCSV(b, strings.NewReader(csv))
	if err == nil {
		t.Fatal("expected error for unknown account, got nil")
	}
	if !strings.Contains(err.Error(), "unknown account") {
		t.Fatalf("expected 'unknown account' error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "finador account add") {
		t.Fatalf("expected hint 'finador account add' in error, got: %v", err)
	}
	// No account should have been created.
	if len(b.Accounts) != 0 {
		t.Errorf("account was created on the fly: %v", b.Accounts)
	}
}

func TestResolveAccount(t *testing.T) {
	b := domain.NewBook()
	// ResolveAccount errors on unknown account.
	_, err := ResolveAccount(b, "My Bank")
	if err == nil || !strings.Contains(err.Error(), "unknown account") {
		t.Fatalf("expected unknown account error, got: %v", err)
	}
	if !strings.Contains(err.Error(), "finador account add") {
		t.Fatalf("expected hint in error, got: %v", err)
	}

	// Pre-declare it; now it resolves.
	acc := &domain.Account{ID: "mybank", Name: "My Bank", Currency: domain.EUR}
	if err := b.AddAccount(acc); err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveAccount(b, "My Bank")
	if err != nil {
		t.Fatalf("ResolveAccount after add: %v", err)
	}
	if resolved.ID != acc.ID {
		t.Fatalf("resolved wrong account: %v", resolved)
	}

	// Second call also resolves.
	resolved2, err := ResolveAccount(b, "My Bank")
	if err != nil || resolved2.ID != acc.ID {
		t.Fatalf("second resolve = %v, %v", resolved2, err)
	}

	// Empty ref always errors.
	if _, err := ResolveAccount(b, ""); err == nil {
		t.Fatal("expected error on empty ref")
	}
}

func TestEnsureAsset(t *testing.T) {
	b := domain.NewBook()
	// EnsureAsset creates on ErrNotFound
	asset, err := EnsureAsset(b, "NVDA", domain.USD, "tech")
	if err != nil {
		t.Fatal(err)
	}
	if asset.Name != "NVDA" || asset.Kind != domain.Security || asset.Currency != domain.USD {
		t.Fatalf("asset = %+v", asset)
	}
	// second call resolves
	asset2, err := EnsureAsset(b, "NVDA", domain.EUR, "")
	if err != nil || asset2.ID != asset.ID {
		t.Fatalf("second asset resolve = %v, %v", asset2, err)
	}
}

func TestImportCSVMatchesAssetsExactly(t *testing.T) {
	b := domain.NewBook()
	addAccount(t, b, "CTO Meridia", domain.USD)
	if err := b.AddAsset(&domain.Asset{ID: "vt", Kind: domain.Security, Name: "VT", Ticker: "VT", Currency: domain.USD}); err != nil {
		t.Fatal(err)
	}
	csv := "date,kind,account,asset,quantity,amount,currency\n2026-01-15,buy,CTO Meridia,V,10,2800,USD\n"
	added, skipped, err := ImportCSV(b, strings.NewReader(csv))
	if err != nil || added != 1 || skipped != 0 {
		t.Fatalf("added=%d skipped=%d err=%v", added, skipped, err)
	}
	if len(b.Assets) != 2 {
		t.Fatalf("expected V to be created alongside VT, got %d assets", len(b.Assets))
	}
	if b.Transactions[0].Asset == "vt" {
		t.Fatalf("CSV row for V was booked onto VT")
	}
	v, err := b.AssetExact("V")
	if err != nil || b.Transactions[0].Asset != v.ID {
		t.Fatalf("expected transaction on new asset V, got %v (err=%v)", b.Transactions[0].Asset, err)
	}
}

func TestImportPropagatesAmbiguity(t *testing.T) {
	b := domain.NewBook()
	// Pre-declare the account so the asset ambiguity is what we're testing.
	addAccount(t, b, "PEA", domain.EUR)
	// Inject both assets directly to simulate a legacy/corrupted book
	// with colliding aliases - AddAsset would now reject them.
	b.Assets = append(b.Assets,
		&domain.Asset{ID: "a1", Kind: domain.Security, Name: "Un", Aliases: []string{"dup"}, Currency: domain.EUR},
		&domain.Asset{ID: "a2", Kind: domain.Security, Name: "Deux", Aliases: []string{"dup"}, Currency: domain.EUR},
	)
	csv := "date,kind,account,asset,quantity,price,currency\n2026-01-15,buy,PEA,dup,1,10,EUR\n"
	if _, _, err := ImportCSV(b, strings.NewReader(csv)); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("err = %v, attendu ambiguïté propagée", err)
	}
}

// The already-booked guard, on the library side: which live transactions a
// statement line is allowed to recognise as itself.
func TestManualMatches(t *testing.T) {
	b := domain.NewBook()
	addAccount(t, b, "CTO Meridia", domain.EUR)
	line := domain.Transaction{
		Date: domain.Date{Year: 2026, Month: time.January, Day: 20}, Account: "cto-meridia",
		Asset: "cw8", Kind: domain.Buy, Quantity: decimal.NewFromInt(20),
		Amount:     domain.Money{Amount: decimal.NewFromInt(9007), Currency: domain.EUR},
		ImportHash: "ibkr:8451327",
	}
	// Every candidate is the same event with one thing changed.
	manual := func(fn func(*domain.Transaction)) domain.Transaction {
		t := line
		t.ImportHash = "" // hand-entered: no fingerprint
		fn(&t)
		return t
	}
	tests := []struct {
		name  string
		tx    domain.Transaction
		match bool
	}{
		{"the same event", manual(func(*domain.Transaction) {}), true},
		{"a rounding, within 0.5 %", manual(func(t *domain.Transaction) {
			t.Amount.Amount = decimal.RequireFromString("8961.965")
		}), true},
		{"past 0.5 %", manual(func(t *domain.Transaction) {
			t.Amount.Amount = decimal.RequireFromString("8961.96")
		}), false},
		{"another currency", manual(func(t *domain.Transaction) { t.Amount.Currency = domain.USD }), false},
		{"another quantity", manual(func(t *domain.Transaction) { t.Quantity = decimal.NewFromInt(21) }), false},
		{"already imported", manual(func(t *domain.Transaction) { t.ImportHash = "meridia:1" }), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b.Transactions = nil
			stored := b.Add(tc.tx)
			hits := ManualMatches(b, line)
			if got := len(hits) == 1 && hits[0] == stored; got != tc.match {
				t.Fatalf("matched=%v (%d hits), want %v", got, len(hits), tc.match)
			}
			if !tc.match {
				return
			}
			// Adopting the line changes the fingerprint and nothing else.
			before := *stored
			Adopt(stored, line.ImportHash)
			before.ImportHash = line.ImportHash
			if *stored != before {
				t.Errorf("adoption changed more than the fingerprint: %+v", *stored)
			}
			if !b.HasImportHash(line.ImportHash) {
				t.Error("the adopted transaction does not answer the dedup rule")
			}
		})
	}
}

// TestImportCSVRejectsMalformedTrade: a buy names its asset and a quantity,
// as the web form and `asset buy` already require; nothing is created.
func TestImportCSVRejectsMalformedTrade(t *testing.T) {
	for _, csv := range []string{
		"date,kind,account,amount,currency\n2026-01-02,buy,Envelope,99,EUR\n",
		"date,kind,account,asset,amount,currency\n2026-01-02,buy,Envelope,GTWR,99,EUR\n",
		"date,kind,account,asset,quantity,amount,currency\n2026-01-02,sell,Envelope,GTWR,0,99,EUR\n",
	} {
		b := domain.NewBook()
		addAccount(t, b, "Envelope", domain.EUR)
		if _, _, err := ImportCSV(b, strings.NewReader(csv)); err == nil {
			t.Errorf("malformed trade imported:\n%s", csv)
		}
		if len(b.Transactions) != 0 {
			t.Errorf("a rejected line left %d transaction(s)", len(b.Transactions))
		}
	}
}

func TestCSVUnitPriceNeedsQuantity(t *testing.T) {
	for _, kind := range []string{"deposit", "withdraw", "statement", "fee"} {
		b := domain.NewBook()
		addAccount(t, b, "Envelope", domain.EUR)
		csv := "date,kind,account,price\n2026-04-01," + kind + ",Envelope,18.75\n"
		if _, _, err := ImportCSV(b, strings.NewReader(csv)); err == nil {
			t.Errorf("%s imported a zero amount from a unit price without a quantity", kind)
		}
	}
}

func TestCSVValidatesSecurityStatementsAgainstTheWholeImport(t *testing.T) {
	const header = "date,kind,account,asset,quantity,amount\n"
	const statement = "2026-01-02,statement,Envelope,Fict,,60\n"
	const buy = "2026-01-02,buy,Envelope,Fict,2,40\n"
	b := domain.NewBook()
	addAccount(t, b, "Envelope", domain.EUR)
	if _, _, err := ImportCSV(b, strings.NewReader(header+statement)); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("unheld security statement: error=%v", err)
	}
	if len(b.Assets) != 0 || len(b.Transactions) != 0 {
		t.Fatal("rejected import changed the book")
	}
	for i := 0; i < 2; i++ {
		added, skipped, err := ImportCSV(b, strings.NewReader(header+statement+buy))
		if err != nil || added != (1-i)*2 || skipped != i*2 {
			t.Fatalf("pass %d: added %d skipped %d error %v", i, added, skipped, err)
		}
	}
}
