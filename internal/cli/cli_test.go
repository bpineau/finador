package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"finador/internal/cli"
	"finador/internal/domain"
	"finador/internal/market"
	"finador/internal/store"
)

// tryRun runs finador against db, password supplied via the environment,
// Keychain disabled so tests never touch the real keychain.
// --offline is always added: no offline-harness test hits the network.
func tryRun(t *testing.T, db string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("FINADOR_PASSWORD", "secret-de-test")
	var out bytes.Buffer
	cmd := cli.New()
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--db", db, "--no-keychain", "--offline"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func run(t *testing.T, db string, args ...string) string {
	t.Helper()
	out, err := tryRun(t, db, args...)
	if err != nil {
		t.Fatalf("finador %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func newDB(t *testing.T) string {
	t.Helper()
	db := filepath.Join(t.TempDir(), "test.fin")
	run(t, db, "init")
	return db
}

func TestInitCreatesFile(t *testing.T) {
	db := newDB(t)
	if _, err := os.Stat(db); err != nil {
		t.Fatal(err)
	}
	if _, err := tryRun(t, db, "init"); err == nil {
		t.Fatal("init sur un fichier existant devrait échouer")
	}
}

func TestAssetAddSetList(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "Patrimoine")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--name", "Amundi MSCI World", "--group", "actions/monde")
	run(t, db, "asset", "add", "Maison à Rénover", "--kind", "property", "--group", "immo")
	out := run(t, db, "asset", "list")
	for _, want := range []string{"cw8", "CW8.PA", "actions/monde", "Maison à Rénover", "property"} {
		if !strings.Contains(out, want) {
			t.Errorf("asset list: %q manquant dans:\n%s", want, out)
		}
	}
	// dated estimate; the default envelope is the only existing account
	out = run(t, db, "asset", "set", "Maison à Rénover", "450000", "--at", "2026-06-01")
	for _, want := range []string{"450000 EUR", "2026-06-01"} {
		if !strings.Contains(out, want) {
			t.Errorf("asset set: %q manquant dans %q", want, out)
		}
	}
}

func TestAccountAddAndList(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "account", "add", "CTO Meridia", "--tax", "gains:30%", "--ccy", "USD")
	out := run(t, db, "account", "list")
	for _, want := range []string{"PEA Zephyr", "gains:17.2%", "CTO Meridia", "USD"} {
		if !strings.Contains(out, want) {
			t.Errorf("list: %q manquant dans:\n%s", want, out)
		}
	}
	if _, err := tryRun(t, db, "account", "add", "PEA Zephyr"); err == nil {
		t.Fatal("doublon accepté")
	}
}

// txIDOf returns the id (first column) of the single tx-list line containing
// kind; fails the test otherwise.
func txIDOf(t *testing.T, db, kind string) string {
	t.Helper()
	out := run(t, db, "tx", "list", "--kind", kind)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[2] == kind {
			return fields[0]
		}
	}
	t.Fatalf("no %s line in tx list:\n%s", kind, out)
	return ""
}

func TestTxListEditRm(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")
	run(t, db, "cash", "set", "PEA Zephyr", "12500", "--at", "2026-06-02")

	out := run(t, db, "tx", "list")
	if !strings.Contains(out, "buy") || !strings.Contains(out, "statement") {
		t.Fatalf("tx list:\n%s", out)
	}
	if out = run(t, db, "tx", "list", "--kind", "buy"); strings.Contains(out, "statement") {
		t.Fatalf("filtre --kind inopérant:\n%s", out)
	}

	buyID := txIDOf(t, db, "buy")
	run(t, db, "tx", "edit", buyID, "--qty", "12", "--total", "6600")
	if out = run(t, db, "tx", "list", "--kind", "buy"); !strings.Contains(out, "6600 EUR") {
		t.Fatalf("edit inopérant:\n%s", out)
	}

	stmtID := txIDOf(t, db, "statement")
	run(t, db, "tx", "rm", stmtID)
	if out = run(t, db, "tx", "list"); strings.Contains(out, "statement") {
		t.Fatalf("rm inopérant:\n%s", out)
	}
	if _, err := tryRun(t, db, "tx", "rm", "zzzzzzzz"); err == nil {
		t.Fatal("rm d'un ID inconnu aurait dû échouer")
	}
}

func TestImportCommand(t *testing.T) {
	db := newDB(t)
	// Accounts must be declared before import.
	run(t, db, "account", "add", "PEA")
	csvPath := filepath.Join(t.TempDir(), "txs.csv")
	content := "date,kind,account,asset,quantity,price,amount,currency,group,note\n" +
		"2026-01-15,buy,PEA,CW8.PA,10,550,,EUR,actions/monde,\n"
	if err := os.WriteFile(csvPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := run(t, db, "import", csvPath); !strings.Contains(out, "1 imported, 0 skipped") {
		t.Fatalf("import: %q", out)
	}
	if out := run(t, db, "import", csvPath); !strings.Contains(out, "0 imported, 1 skipped") {
		t.Fatalf("re-import: %q", out)
	}
	// Unknown account fails with actionable error.
	badPath := filepath.Join(t.TempDir(), "bad.csv")
	badContent := "date,kind,account,amount,currency\n2026-01-20,deposit,UndeclaredBank,100,EUR\n"
	if err := os.WriteFile(badPath, []byte(badContent), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := tryRun(t, db, "import", badPath)
	if err == nil || !strings.Contains(out+err.Error(), "unknown account") {
		t.Fatalf("import with undeclared account should fail: err=%v out=%q", err, out)
	}
}

// An Interactive Brokers activity statement: sections, a repeated header,
// Total lines, an unsupported section. Fictitious account and amounts.
const ibkrStatement = "Statement,Header,Field Name,Field Value\r\n" +
	"Statement,Data,Account,U1234567\r\n" +
	"Trades,Header,DataDiscriminator,Asset Category,Currency,Symbol,Date/Time,Quantity,T. Price,Proceeds,Comm/Fee,Basis,Code\r\n" +
	"Trades,Data,Order,Stocks,EUR,CW8,\"2026-01-20, 09:12:00\",20,450.25,\"-9,005\",-2,\"9,007\",O\r\n" +
	"Trades,Total,,Stocks,EUR,,,,,\"-9,005\",-2,,\r\n" +
	"Deposits & Withdrawals,Header,Currency,Settle Date,Description,Amount\r\n" +
	"Deposits & Withdrawals,Data,EUR,2026-01-05,Electronic Fund Transfer,\"10,000\"\r\n" +
	"Fees,Header,Subtitle,Currency,Date,Description,Amount\r\n" +
	"Fees,Data,Other Fees,EUR,2026-02-28,Market data subscription,-10\r\n" +
	"Corporate Actions,Header,Asset Category,Currency,Report Date,Date/Time,Description,Quantity,Proceeds,Value,Realized P/L,Code\r\n" +
	"Corporate Actions,Data,Stocks,EUR,2026-03-02,\"2026-03-01, 20:25:00\",\"CW8(LU1681043599) Split 4 for 1 (CW8, AMUNDI MSCI WORLD, LU1681043599)\",60,0,0,0,\r\n"

func TestImportIBKRCommand(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia")
	path := filepath.Join(t.TempDir(), "ActivityStatement.csv")
	if err := os.WriteFile(path, []byte("\ufeff"+ibkrStatement), 0o600); err != nil {
		t.Fatal(err)
	}

	// The securities must be declared, or the import names the missing ones.
	out, err := tryRun(t, db, "import", "--format", "ibkr", "--account", "CTO Meridia", path)
	if err == nil || !strings.Contains(out+err.Error(), "CW8") {
		t.Fatalf("undeclared security should fail: err=%v out=%q", err, out)
	}

	out = run(t, db, "import", "--format", "ibkr", "--account", "CTO Meridia", "--create-missing", path)
	if !strings.Contains(out, "2 imported, 0 skipped") {
		t.Fatalf("import: %q", out)
	}
	if !strings.Contains(out, "not imported: Corporate Actions (1), Fees (1)") {
		t.Fatalf("unsupported sections should be reported: %q", out)
	}
	// A corporate action moves a position, so it is named, not just counted:
	// nothing but a hand-typed correction can follow it.
	for _, want := range []string{"corporate actions", "2026-03-02", "CW8", "Split 4 for 1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("corporate action not reported (%q missing): %q", want, out)
		}
	}
	if out := run(t, db, "import", "--format", "ibkr", "--account", "CTO Meridia", path); !strings.Contains(out, "0 imported, 2 skipped") {
		t.Fatalf("re-import: %q", out)
	}
	// The buy carries its commission: 9005 + 2.
	if out := run(t, db, "tx", "list", "--kind", "buy"); !strings.Contains(out, "9007") {
		t.Fatalf("tx list: %q", out)
	}

	// Guards: the account is required, and the csv format takes neither flag.
	if _, err := tryRun(t, db, "import", "--format", "ibkr", path); err == nil {
		t.Error("--format ibkr without --account should fail")
	}
	if _, err := tryRun(t, db, "import", "--account", "CTO Meridia", path); err == nil {
		t.Error("--account with the csv format should fail")
	}
	if _, err := tryRun(t, db, "import", "--format", "saxo", path); err == nil {
		t.Error("an unknown format should fail")
	}
}

// A statement covering a trade already entered by hand: the guard, then
// --reconcile, then the replay that skips it for good.
func TestImportIBKRGuardsHandEnteredLines(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia")
	run(t, db, "asset", "add", "CW8")
	// The same trade the statement carries: 20 shares on 2026-01-20 for 9007
	// EUR (the statement folds its 2 EUR commission into that total).
	run(t, db, "asset", "buy", "CW8", "20", "@450.35", "2026-01-20")

	path := filepath.Join(t.TempDir(), "ActivityStatement.csv")
	if err := os.WriteFile(path, []byte(ibkrStatement), 0o600); err != nil {
		t.Fatal(err)
	}
	buyID := txIDOf(t, db, "buy")
	statement := []string{"import", "--format", "ibkr", "--account", "CTO Meridia"}
	importing := func(t *testing.T, args ...string) string {
		t.Helper()
		return run(t, db, append(append([]string{}, statement...), args...)...)
	}

	// Contradictory policies, and flags the csv format does not take.
	if _, err := tryRun(t, db, append(statement, "--no-guard", "--reconcile", path)...); err == nil {
		t.Error("--no-guard with --reconcile should fail")
	}
	if _, err := tryRun(t, db, "import", "--since", "2026-01-01", path); err == nil {
		t.Error("--since with the csv format should fail")
	}

	// --since ignores the years already booked: both lines are out of range.
	if out := importing(t, "--since", "2026-02-01", path); !strings.Contains(out, "0 imported, 0 skipped (duplicates), 2 before --since") {
		t.Fatalf("--since: %q", out)
	}

	// --dry-run reports and writes nothing: the deposit would be imported,
	// the trade is recognised as the manual entry.
	out := importing(t, "--dry-run", path)
	for _, want := range []string{
		"1 imported, 0 skipped (duplicates), 1 matched (manual entries) (dry run: nothing written)",
		"matches manual entry " + buyID,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("--dry-run: %q missing from:\n%s", want, out)
		}
	}
	if list := run(t, db, "tx", "list"); strings.Contains(list, "deposit") {
		t.Fatalf("--dry-run wrote to the ledger:\n%s", list)
	}

	// For real: the deposit lands, the hand-entered trade is left alone.
	if out := importing(t, path); !strings.Contains(out, "1 imported, 0 skipped (duplicates), 1 matched (manual entries)") {
		t.Fatalf("guarded import: %q", out)
	}

	// --reconcile adopts the manual entry instead of skipping its line.
	out = importing(t, "--reconcile", path)
	for _, want := range []string{"0 imported, 1 skipped (duplicates), 1 adopted (manual entries)", "adopted manual entry " + buyID} {
		if !strings.Contains(out, want) {
			t.Fatalf("--reconcile: %q missing from:\n%s", want, out)
		}
	}
	// Nothing but the fingerprint changed, and there is still ONE buy.
	list := run(t, db, "tx", "list", "--kind", "buy")
	if !strings.Contains(list, "9007 EUR") || strings.Count(list, "buy") != 1 {
		t.Fatalf("the adopted trade changed:\n%s", list)
	}

	// From now on the statement is idempotent, and an edit does not undo it.
	if out := importing(t, path); !strings.Contains(out, "0 imported, 2 skipped (duplicates)") {
		t.Fatalf("replay after --reconcile: %q", out)
	}
	run(t, db, "tx", "edit", buyID, "--note", "checked against the statement")
	if out := importing(t, path); !strings.Contains(out, "0 imported, 2 skipped (duplicates)") {
		t.Fatalf("replay after an edit: %q", out)
	}
	if list := run(t, db, "tx", "list", "--kind", "buy"); !strings.Contains(list, "checked against the statement") {
		t.Fatalf("the edit was lost:\n%s", list)
	}

	// --no-guard is the way back: the line is imported, duplicate or not.
	run(t, db, "tx", "edit", buyID, "--note", "")
	run(t, db, "tx", "rm", txIDOf(t, db, "deposit"))
	if out := importing(t, "--no-guard", path); !strings.Contains(out, "1 imported, 1 skipped (duplicates)") {
		t.Fatalf("--no-guard: %q", out)
	}
}

func TestConfigSetGet(t *testing.T) {
	db := newDB(t)
	run(t, db, "config", "set", "risk-free", "2.4%")
	if out := run(t, db, "config", "get", "risk-free"); !strings.Contains(out, "2.4%") {
		t.Fatalf("config get: %q", out)
	}
	if l := configLine(t, run(t, db, "config", "get"), "risk-free"); !strings.Contains(l, "= 2.4%") {
		t.Fatalf("config get (tout): %q", l)
	}
}

// configLine returns the `config get` line describing key.
func configLine(t *testing.T, out, key string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if fields := strings.Fields(l); len(fields) > 0 && fields[0] == key {
			return l
		}
	}
	t.Fatalf("no line for %q in:\n%s", key, out)
	return ""
}

// TestConfigGetShowsPathsDefaultsAndUnknownKeys: `config get` is the one place
// that shows where the settings live, every key finador understands, and the
// keys it does not.
func TestConfigGetShowsPathsDefaultsAndUnknownKeys(t *testing.T) {
	t.Setenv("FINADOR_CONFIG_DIR", t.TempDir())
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "config", "set", "risk-free", "2.5%")
	run(t, db, "config", "set", "made-up", "x")

	out := run(t, db, "config", "get")
	for _, want := range []string{"# ledger: " + db, "# config: ", "(source = local)"} {
		if !strings.Contains(out, want) {
			t.Errorf("config get: %q missing from:\n%s", want, out)
		}
	}
	for _, c := range []struct{ key, want string }{
		{"risk-free", "= 2.5%"},           // set in the ledger, no comment
		{"currency", "= EUR  # default"},  // unset, documented default
		{"default-account", "=  # unset"}, // unset, no default
		{"made-up", "= x  # unknown"},     // set but not a key finador knows
	} {
		if l := configLine(t, out, c.key); !strings.Contains(strings.Join(strings.Fields(l), " "), strings.Join(strings.Fields(c.want), " ")) {
			t.Errorf("config get %s: %q, want it to carry %q", c.key, l, c.want)
		}
	}
	if l := configLine(t, out, "risk-free"); strings.HasSuffix(l, " ") {
		t.Errorf("no trailing padding on a line without a comment: %q", l)
	}
	if !strings.HasPrefix(out, "# ledger: ") {
		t.Errorf("config get must start with the ledger path:\n%s", out)
	}
	// one key still prints one raw value, now the effective one
	if got := run(t, db, "config", "get", "keychain-ttl"); strings.TrimSpace(got) != "12h" {
		t.Errorf("config get keychain-ttl = %q, want the default 12h", got)
	}
	// an unknown key is still set, with a warning
	if out := run(t, db, "config", "set", "typo-key", "8h"); !strings.Contains(out, "unknown config key") {
		t.Errorf("config set should warn on an unknown key:\n%s", out)
	}
}

func TestCurrencyNormalized(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "Compte US", "--ccy", "usd")
	if out := run(t, db, "account", "list"); !strings.Contains(out, "USD") {
		t.Fatalf("devise non normalisée:\n%s", out)
	}
	if _, err := tryRun(t, db, "account", "add", "Compte X", "--ccy", "banana"); err == nil {
		t.Fatal("devise invalide acceptée")
	}
}

// fakeSource serves deterministic market data to the CLI tests.
type fakeSource struct{}

func (fakeSource) Resolve(_ context.Context, q string) (market.SymbolInfo, error) {
	if strings.EqualFold(q, "CW8.PA") {
		return market.SymbolInfo{Symbol: "CW8.PA", Name: "Amundi MSCI World UCITS ETF"}, nil
	}
	if strings.EqualFold(q, "ERES_DATADOG") || q == "990000124099" {
		// An employee-savings fund: the catalog id resolves to a share code,
		// the same shape pofo's airfund source has.
		return market.SymbolInfo{Symbol: "990000124099", Name: "Actions Datadog C"}, nil
	}
	return market.SymbolInfo{}, domain.ErrNotFound
}

func (fakeSource) Intraday(_ context.Context, _ market.Ref) (market.IntradayData, error) {
	return market.IntradayData{}, market.ErrNotCovered
}

func (fakeSource) Latest(_ context.Context, _ market.Ref) (market.Quote, error) {
	return market.Quote{}, market.ErrNotCovered
}

func (fakeSource) Daily(_ context.Context, ref market.Ref, _ domain.Date) (market.DailyData, error) {
	day := func(s string) domain.Date {
		d, err := domain.ParseDate(s)
		if err != nil {
			panic(err)
		}
		return d
	}
	switch ref.Symbol {
	case "CW8.PA":
		return market.DailyData{Currency: domain.EUR, Closes: []domain.PricePoint{
			{Date: day("2026-06-01"), Close: 550},
			{Date: day("2026-06-05"), Close: 560},
		}}, nil
	case "EURUSD=X":
		return market.DailyData{Currency: domain.USD, Closes: []domain.PricePoint{
			{Date: day("2026-01-01"), Close: 1.10},
			{Date: day("2026-06-01"), Close: 1.10},
			{Date: day("2026-06-05"), Close: 1.10},
		}}, nil
	case "GBPUSD=X":
		return market.DailyData{Currency: domain.USD, Closes: []domain.PricePoint{
			{Date: day("2026-01-01"), Close: 1.25},
			{Date: day("2026-06-01"), Close: 1.25},
			{Date: day("2026-06-05"), Close: 1.25},
		}}, nil
	case "ERES_DATADOG", "990000124099":
		return market.DailyData{Currency: domain.EUR, Closes: []domain.PricePoint{
			{Date: day("2026-06-01"), Close: 200},
			{Date: day("2026-06-05"), Close: 208},
		}}, nil
	}
	return market.DailyData{}, domain.ErrNotFound
}

// tryRunNet runs finador WITHOUT --offline, using the fake Source.
func tryRunNet(t *testing.T, db string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("FINADOR_PASSWORD", "secret-de-test")
	var out bytes.Buffer
	cmd := cli.New(cli.WithSource(fakeSource{}))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--db", db, "--no-keychain"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func runNet(t *testing.T, db string, args ...string) string {
	t.Helper()
	out, err := tryRunNet(t, db, args...)
	if err != nil {
		t.Fatalf("finador %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// countingSource counts spot lookups on top of fakeSource.
type countingSource struct {
	fakeSource
	latest atomic.Int32
}

func (c *countingSource) Latest(ctx context.Context, ref market.Ref) (market.Quote, error) {
	c.latest.Add(1)
	return c.fakeSource.Latest(ctx, ref)
}

// TestSpotFreshnessHourly: the first online command runs a spot pass, the
// second within the hour does not (SpotAt persisted in the sidecar cache).
func TestSpotFreshnessHourly(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions")
	run(t, db, "tx", "buy", "cw8", "2", "1100", "2026-06-02")

	src := &countingSource{}
	valueWith := func() {
		t.Helper()
		t.Setenv("FINADOR_PASSWORD", "secret-de-test")
		var out bytes.Buffer
		cmd := cli.New(cli.WithSource(src))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"--db", db, "--no-keychain", "value"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("value: %v\n%s", err, out.String())
		}
	}

	valueWith()
	first := src.latest.Load()
	if first == 0 {
		t.Fatal("first online command must run a spot pass")
	}
	valueWith()
	if got := src.latest.Load(); got != first {
		t.Fatalf("second command within the hour re-spotted: %d → %d calls", first, got)
	}
}

func TestValueEndToEnd(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	out := runNet(t, db, "value", "--net", "--at", "2026-06-05")
	// 10 × 560 = 5600 ; declared cash = the 5000 deposit, untouched by the buy
	// → gross 10600 ; base 5500 (buy) + 5000 (cash) → gain 100 → tax 17.20
	for _, want := range []string{"10600.00 EUR", "17.20 EUR", "10582.80 EUR"} {
		if !strings.Contains(out, want) {
			t.Errorf("value --net: %q manquant dans:\n%s", want, out)
		}
	}

	out = runNet(t, db, "value", "--ccy", "USD", "--at", "2026-06-05")
	if !strings.Contains(out, "11660.00 USD") { // 10600 × 1.10
		t.Errorf("value USD:\n%s", out)
	}

	// the cache then enables offline mode
	out = run(t, db, "value", "--at", "2026-06-05")
	if !strings.Contains(out, "10600.00 EUR") {
		t.Errorf("value --offline après cache:\n%s", out)
	}
}

func TestRefreshCommand(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	out := runNet(t, db, "refresh")
	if !strings.Contains(out, "refreshed") {
		t.Errorf("refresh: %q", out)
	}
	if _, err := tryRun(t, db, "refresh"); err == nil {
		t.Fatal("refresh en --offline aurait dû échouer")
	}
}

func TestAssetAddResolvesFromYahoo(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA")
	out := runNet(t, db, "asset", "add", "cw8.pa", "--group", "actions/monde")
	if !strings.Contains(out, "Amundi MSCI World UCITS ETF") {
		t.Errorf("résolution Yahoo absente: %q", out)
	}
	list := run(t, db, "asset", "list")
	if !strings.Contains(list, "CW8.PA") { // canonical ticker resolved
		t.Errorf("asset list:\n%s", list)
	}
}

// A catalog identifier that resolves to a worse symbol (an employee-savings
// fund keyed by "ERES_DATADOG" resolving to its share code "990000124099")
// keeps the typed id as its ticker, so a later buy by that id finds the asset
// instead of re-resolving and colliding on the share code.
func TestAssetAddKeepsCatalogTicker(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEE Halcyon")
	runNet(t, db, "asset", "add", "ERES_DATADOG", "--ccy", "EUR", "--group", "equities/us/tech", "--alias", "eres-ddog")
	list := run(t, db, "asset", "list")
	if !strings.Contains(list, "ERES_DATADOG") || strings.Contains(list, "990000124099") {
		t.Errorf("ticker should stay ERES_DATADOG, not the share code:\n%s", list)
	}
	// The buy by the typed ticker must find the existing asset, not collide.
	out := runNet(t, db, "asset", "buy", "ERES_DATADOG", "125", "1750", "2024-01-15", "--account", "PEE Halcyon", "--ccy", "EUR")
	if strings.Contains(out, "already exists") || strings.Contains(out, "already used") {
		t.Errorf("buy by ticker collided:\n%s", out)
	}
	txs := run(t, db, "tx", "list", "--account", "PEE Halcyon")
	if !strings.Contains(txs, "125") {
		t.Errorf("buy not recorded:\n%s", txs)
	}
}

func TestValueDisplayFXMissing(t *testing.T) {
	// GBP is neither an account nor an asset currency: the normal refresh does
	// not cover it. ensureDisplayFX must fetch it on demand (the fakeSource
	// serves GBPUSD=X) so that --ccy GBP works.
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	// First fill the EUR cache (needed to have prices)
	runNet(t, db, "value", "--at", "2026-06-05")

	// A fakeSource without GBPUSD=X: we use the standard fakeSource that now serves it,
	// but the GBP series is not in the cache initially → ensureDisplayFX fetches it.
	out := runNet(t, db, "value", "--ccy", "GBP", "--at", "2026-06-05")
	// 10600 EUR × 1.10/1.25 = 9328.00 GBP
	if !strings.Contains(out, "9328.00 GBP") {
		t.Errorf("value --ccy GBP: %q", out)
	}

	// Mark the cached GBP series stale (fetched yesterday with an old rate):
	// ensureDisplayFX must refresh it instead of freezing at the first fetch.
	f, err := store.Open(db, "secret-de-test")
	if err != nil {
		t.Fatal(err)
	}
	gbp := f.Book.Market.FXSeries("GBP")
	gbp.Points = []domain.PricePoint{{Date: mustCLIDate(t, "2026-01-01"), Close: 1.00}}
	gbp.FetchedAt = domain.Today().AddDays(-1)
	gbp.HistFrom = mustCLIDate(t, "2026-01-01")
	if err := f.SaveCache(); err != nil {
		t.Fatal(err)
	}

	out = runNet(t, db, "value", "--ccy", "GBP", "--at", "2026-06-05")
	if !strings.Contains(out, "9328.00 GBP") {
		t.Errorf("value --ccy GBP after stale cache: %q", out)
	}
}

func TestPerfEndToEnd(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	out := runNet(t, db, "perf", "--to", "2026-06-05")
	// series: 5000 of declared cash flat until June 1st, when the buy adds
	// 10×550 against a flow of the same size (neutral); on 06-05 the position
	// is worth 5600, so 10600/10500 → TWR since inception = +0.95 %. The idle
	// 5000 dilutes the position's +1.82 %: cash the envelope really holds.
	// 146 days of history: vol/Sharpe/Sortino shown, CAGR hidden (< 1 year).
	for _, want := range []string{"PERIOD", "TWR", "inception", "+0.95%",
		"GAIN (EUR)", "+100.00", // money P&L, net of contributions (10×(560−550))
		"tracking since 2026-01-10 (146 d)", "Sharpe", "Sortino", "max drawdown"} {
		if !strings.Contains(out, want) {
			t.Errorf("perf: %q manquant dans:\n%s", want, out)
		}
	}
	// XIRR is gone for good: opaque jargon, annualized noise on short spans.
	if strings.Contains(out, "XIRR") {
		t.Errorf("XIRR ne devrait plus apparaître:\n%s", out)
	}
	// CAGR only makes sense at ≥ 1 year: hidden here.
	if strings.Contains(out, "CAGR") {
		t.Errorf("CAGR ne devrait pas apparaître sous 1 an d'historique:\n%s", out)
	}

	// nonexistent scope → clean error
	if _, err := tryRun(t, db, "perf", "nimporte"); err == nil {
		t.Fatal("portée inconnue acceptée")
	}
}

func TestChartEndToEnd(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	out := runNet(t, db, "chart", "--to", "2026-06-05")
	hasBraille := false
	for _, r := range out {
		if r > 0x2800 && r <= 0x28FF {
			hasBraille = true
			break
		}
	}
	if !hasBraille {
		t.Errorf("no braille character:\n%s", out)
	}
	// The frame: value labels in the gutter, axes, month time labels.
	for _, want := range []string{"10600", "┤", "└", "2026-01", "2026-06"} {
		if !strings.Contains(out, want) {
			t.Errorf("chart: %q manquant dans:\n%s", want, out)
		}
	}
	// --net also produces a curve
	if out := runNet(t, db, "chart", "--net", "--to", "2026-06-05"); !strings.Contains(out, "net") {
		t.Errorf("chart --net:\n%s", out)
	}
	// --label scopes the curve like perf/value do.
	run(t, db, "label", "add", "retraite", "--account", "PEA Zephyr", "--asset", "cw8")
	if out := runNet(t, db, "chart", "--label", "retraite", "--to", "2026-06-05"); !strings.Contains(out, "retraite") {
		t.Errorf("chart --label:\n%s", out)
	}
	// scope argument and --label together: the shared error.
	if _, err := tryRunNet(t, db, "chart", "cw8", "--label", "retraite"); err == nil {
		t.Fatal("chart avec scope ET --label devrait échouer")
	}
}

func TestAddTradeCashAndFlows(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")

	out := run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")
	for _, want := range []string{"buy", "5500 EUR", "PEA Zephyr"} {
		if !strings.Contains(out, want) {
			t.Errorf("achat: %q manquant dans %q", want, out)
		}
	}
	out = run(t, db, "asset", "sell", "cw8", "4", "2310", "2026-06-05") // sell, total amount
	if !strings.Contains(out, "sell") || !strings.Contains(out, "2310 EUR") {
		t.Errorf("vente: %q", out)
	}
	// negative quantity is possible via asset buy, behind -- (otherwise pflag reads -2 as a flag)
	out = run(t, db, "asset", "buy", "--", "cw8", "-2", "@577", "2026-06-06")
	if !strings.Contains(out, "sell") || !strings.Contains(out, "1154 EUR") {
		t.Errorf("vente via qté négative: %q", out)
	}
	if _, err := tryRun(t, db, "asset", "buy", "cw8", "5"); err == nil {
		t.Fatal("prix manquant accepté")
	}

	out = run(t, db, "cash", "set", "PEA Zephyr", "12500")
	if !strings.Contains(out, "12500 EUR") {
		t.Errorf("cash set: %q", out)
	}
	out = run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	if !strings.Contains(out, "deposit") || !strings.Contains(out, "5000 EUR") {
		t.Errorf("deposit: %q", out)
	}
	out = run(t, db, "cash", "withdraw", "PEA Zephyr", "1000")
	if !strings.Contains(out, "withdraw") {
		t.Errorf("withdraw: %q", out)
	}
}

// A trade never spends declared cash, so re-declaring a balance that dropped
// because it was invested books the gap as performance. `cash set` warns and
// points at `cash withdraw`; an account that has not traded stays quiet.
func TestCashSetWarnsAfterTrades(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia")
	run(t, db, "account", "add", "Livret A")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")

	run(t, db, "cash", "set", "CTO Meridia", "10000", "--at", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01", "--account", "CTO Meridia")

	out := run(t, db, "cash", "set", "CTO Meridia", "4500", "--at", "2026-06-02")
	for _, want := range []string{"warning:", "1 trade(s)", "cash withdraw"} {
		if !strings.Contains(out, want) {
			t.Errorf("cash set après un achat: %q manquant dans %q", want, out)
		}
	}

	// no trade on the account: re-declaring a balance is the normal way to
	// record interest, and must not nag.
	out = run(t, db, "cash", "set", "Livret A", "23000", "--at", "2026-06-02")
	if strings.Contains(out, "warning:") {
		t.Errorf("avertissement injustifié sur un compte sans transaction: %q", out)
	}
}

func TestPerfAndValueExclude(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	// value without cw8: only the declared cash remains
	out := runNet(t, db, "value", "--exclude", "cw8", "--at", "2026-06-05")
	if !strings.Contains(out, "5000.00 EUR") {
		t.Errorf("value --exclude:\n%s", out)
	}
	// perf accepts the same exclusion (comma list)
	out = runNet(t, db, "perf", "--exclude", "cw8", "--to", "2026-06-05")
	if !strings.Contains(out, "inception") {
		t.Errorf("perf --exclude:\n%s", out)
	}
	// unknown reference in --exclude → clean error
	if _, err := tryRun(t, db, "value", "--exclude", "zzz"); err == nil {
		t.Fatal("exclusion inconnue acceptée")
	}
}

func TestValueWhatIfAndByAccount(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	// what-if: cw8 at 600 → 10×600 + 5000 of cash = 11000 gross, +400 vs 10600
	out := runNet(t, db, "value", "--what-if", "cw8=600", "--at", "2026-06-05")
	for _, want := range []string{"11000.00 EUR", "what-if", "+400.00 EUR"} {
		if !strings.Contains(out, want) {
			t.Errorf("what-if: %q manquant dans:\n%s", want, out)
		}
	}
	// breakdown by account
	out = runNet(t, db, "value", "--by", "account", "--at", "2026-06-05")
	if !strings.Contains(out, "PEA Zephyr") {
		t.Errorf("--by account:\n%s", out)
	}
	// clean errors
	if _, err := tryRun(t, db, "value", "--what-if", "zzz=10"); err == nil {
		t.Fatal("what-if sur actif inconnu accepté")
	}
	if _, err := tryRun(t, db, "value", "--what-if", "cw8"); err == nil {
		t.Fatal("what-if sans prix accepté")
	}
	if _, err := tryRun(t, db, "value", "--by", "n'importe"); err == nil {
		t.Fatal("--by invalide accepté")
	}
}

func TestAssetEditAndRm(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions")
	run(t, db, "asset", "add", "VIZR", "--alias", "vizr", "--group", "actions")

	run(t, db, "asset", "edit", "vizr", "--add-alias", "Vizor", "--withholding", "15%")
	out := run(t, db, "asset", "list")
	if !strings.Contains(out, "Vizor") || !strings.Contains(out, "15") {
		t.Errorf("asset list après edit:\n%s", out)
	}
	// the alias resolves
	run(t, db, "asset", "edit", "vizr", "--rm-alias", "Vizor")
	if out = run(t, db, "asset", "list"); strings.Contains(out, "Vizor,") {
		t.Errorf("alias non retiré:\n%s", out)
	}
	// collision refused
	if _, err := tryRun(t, db, "asset", "edit", "vizr", "--add-alias", "CW8.PA"); err == nil {
		t.Fatal("collision d'alias acceptée")
	}
	// rm: refused if referenced, ok otherwise
	run(t, db, "asset", "buy", "cw8", "1", "@550", "2026-06-01")
	if _, err := tryRun(t, db, "asset", "rm", "cw8"); err == nil {
		t.Fatal("rm d'un actif référencé accepté")
	}
	run(t, db, "asset", "rm", "vizr")
	if out = run(t, db, "asset", "list"); strings.Contains(out, "vizr") {
		t.Errorf("vizr devrait avoir disparu:\n%s", out)
	}
}

func TestAccountEdit(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "account", "add", "Savings")
	run(t, db, "account", "edit", "PEA Zephyr", "--add-alias", "p")
	out := run(t, db, "account", "list")
	if !strings.Contains(out, "ALIASES") || !strings.Contains(out, "p") {
		t.Errorf("aliases column:\n%s", out)
	}
	// the alias resolves for entry
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	run(t, db, "cash", "deposit", "p", "1000", "2026-01-10")
	if out := run(t, db, "tx", "list", "--account", "p"); !strings.Contains(out, "deposit") {
		t.Errorf("alias should resolve in tx list:\n%s", out)
	}
	// collision refused, --rm-alias works, editing the rate works
	if _, err := tryRun(t, db, "account", "edit", "Savings", "--add-alias", "PEA Zephyr"); err == nil {
		t.Fatal("alias collision accepted")
	}
	run(t, db, "account", "edit", "p", "--rm-alias", "p", "--tax", "gains:30%")
	if out := run(t, db, "account", "list"); !strings.Contains(out, "gains:30%") {
		t.Errorf("tax edit:\n%s", out)
	}
}

func TestPerfColors(t *testing.T) {
	t.Setenv("NO_COLOR", "") // an inherited NO_COLOR rightly wins over FINADOR_FORCE_COLOR
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	// not a terminal → no color by default
	out := runNet(t, db, "perf", "--to", "2026-06-05")
	if strings.Contains(out, "\x1b[") {
		t.Errorf("ANSI sequences without a terminal:\n%q", out)
	}
	// forced for tests: positive TWRs are green
	t.Setenv("FINADOR_FORCE_COLOR", "1")
	out = runNet(t, db, "perf", "--to", "2026-06-05")
	if !strings.Contains(out, "\x1b[32m") {
		t.Errorf("green missing with FINADOR_FORCE_COLOR:\n%q", out)
	}
	// --no-color wins over forcing
	out = runNet(t, db, "perf", "--no-color", "--to", "2026-06-05")
	if strings.Contains(out, "\x1b[") {
		t.Errorf("--no-color ineffective:\n%q", out)
	}
}

func TestServeRefusesOfflineBindWarning(t *testing.T) {
	db := newDB(t)
	// no real listen: we only check flag validation
	if _, err := tryRun(t, db, "serve", "--addr", "pas-une-adresse"); err == nil {
		t.Fatal("adresse invalide acceptée")
	}
}

func TestAccountRm(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "account", "add", "Savings")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")

	// rm on an account with a transaction is rejected
	run(t, db, "asset", "buy", "cw8", "1", "@550", "2026-06-01", "--account", "PEA Zephyr")
	if _, err := tryRun(t, db, "account", "rm", "PEA Zephyr"); err == nil {
		t.Fatal("rm of referenced account should be rejected")
	}
	// the account must still be there
	out := run(t, db, "account", "list")
	if !strings.Contains(out, "PEA Zephyr") {
		t.Errorf("referenced account disappeared:\n%s", out)
	}

	// rm on an unreferenced account succeeds
	run(t, db, "account", "rm", "Savings")
	out = run(t, db, "account", "list")
	if strings.Contains(out, "Savings") {
		t.Errorf("Savings should have been removed:\n%s", out)
	}

	// rm on unknown account returns an error
	if _, err := tryRun(t, db, "account", "rm", "DoesNotExist"); err == nil {
		t.Fatal("rm of unknown account should fail")
	}
}

func TestAssetDividendAndFee(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")

	out := run(t, db, "asset", "dividend", "cw8", "42.50", "--account", "PEA Zephyr")
	for _, want := range []string{"dividend", "42.5 EUR", "PEA Zephyr"} {
		if !strings.Contains(out, want) {
			t.Errorf("dividend: %q manquant dans %q", want, out)
		}
	}

	out = run(t, db, "asset", "fee", "cw8", "9.90", "--note", "courtage")
	for _, want := range []string{"fee", "9.9 EUR"} {
		if !strings.Contains(out, want) {
			t.Errorf("fee: %q manquant dans %q", want, out)
		}
	}

	// both should appear in tx list
	out = run(t, db, "tx", "list")
	if !strings.Contains(out, "dividend") || !strings.Contains(out, "fee") {
		t.Errorf("dividend/fee missing from tx list:\n%s", out)
	}

	// amounts are always positive, date arg works
	out = run(t, db, "asset", "fee", "cw8", "5.00", "2026-01-15")
	if !strings.Contains(out, "5 EUR") || !strings.Contains(out, "2026-01-15") {
		t.Errorf("fee with date: %q", out)
	}
}

func TestAccountAddAlias(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--alias", "pea", "--alias", "zephyr")

	// aliases listed
	out := run(t, db, "account", "list")
	if !strings.Contains(out, "pea") || !strings.Contains(out, "zephyr") {
		t.Errorf("aliases missing from list:\n%s", out)
	}

	// aliases resolve in commands
	run(t, db, "cash", "deposit", "pea", "5000", "2026-01-10")
	out = run(t, db, "tx", "list", "--account", "zephyr")
	if !strings.Contains(out, "deposit") {
		t.Errorf("alias 'zephyr' did not resolve:\n%s", out)
	}

	// duplicate alias rejected
	run(t, db, "account", "add", "Savings")
	if _, err := tryRun(t, db, "account", "add", "NewBank", "--alias", "pea"); err == nil {
		t.Fatal("duplicate alias should be rejected")
	}
}

// TestMergeCommandUnion: two copies of the same ledger, each with a distinct new
// transaction, union with no loss and no conflict via the CLI.
func TestMergeCommandUnion(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--alias", "pea")
	run(t, db, "cash", "deposit", "pea", "1000", "2026-01-10")

	// A byte copy shares the same header id: it is the same ledger.
	other := filepath.Join(t.TempDir(), "other.fin")
	raw, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Diverge: each copy gets a distinct deposit.
	run(t, db, "cash", "deposit", "pea", "2000", "2026-02-10")
	run(t, other, "cash", "deposit", "pea", "3000", "2026-03-10")

	out := run(t, db, "merge", other)
	if !strings.Contains(out, "conflicts resolved") {
		t.Fatalf("merge summary missing: %q", out)
	}
	// All three deposits survive after merge.
	list := run(t, db, "tx", "list")
	for _, want := range []string{"1000 EUR", "2000 EUR", "3000 EUR"} {
		if !strings.Contains(list, want) {
			t.Errorf("tx %q lost after merge:\n%s", want, list)
		}
	}
}

func TestLabelAddListRm(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--alias", "pea")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")

	out := run(t, db, "label", "add", "retraite", "--asset", "cw8", "--account", "pea")
	if !strings.Contains(out, "retraite") || !strings.Contains(out, "PEA Zephyr") {
		t.Fatalf("label add: %q", out)
	}
	run(t, db, "label", "add", "core", "--asset", "cw8", "--account", "pea")

	// list shows both, with account and asset names
	out = run(t, db, "label", "list")
	for _, want := range []string{"retraite", "core", "PEA Zephyr", "CW8.PA", "ACCOUNT", "ASSET", "LABEL"} {
		if !strings.Contains(out, want) {
			t.Errorf("label list: %q missing in:\n%s", want, out)
		}
	}

	// --name filter (case-insensitive substring)
	if out = run(t, db, "label", "list", "--name", "RETRAI"); !strings.Contains(out, "retraite") || strings.Contains(out, "core") {
		t.Errorf("label list --name filter:\n%s", out)
	}

	// duplicate (same pair + name, case-insensitive) is rejected
	if _, err := tryRun(t, db, "label", "add", "RETRAITE", "--asset", "cw8", "--account", "pea"); err == nil {
		t.Fatal("duplicate label should be rejected")
	}

	// unknown account errors
	if _, err := tryRun(t, db, "label", "add", "x", "--asset", "cw8", "--account", "nope"); err == nil {
		t.Fatal("label add with unknown account should fail")
	}

	// rm by id prefix removes it
	id := strings.Fields(firstLineContaining(t, run(t, db, "label", "list", "--name", "retraite"), "retraite"))[0]
	run(t, db, "label", "rm", id)
	if out = run(t, db, "label", "list"); strings.Contains(out, "retraite") {
		t.Errorf("label rm did not remove retraite:\n%s", out)
	}
	if _, err := tryRun(t, db, "label", "rm", "zzzzzzzz"); err == nil {
		t.Fatal("rm of unknown label should fail")
	}
}

// firstLineContaining returns the first line of out that contains sub.
func firstLineContaining(t *testing.T, out, sub string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, sub) {
			return line
		}
	}
	t.Fatalf("no line containing %q in:\n%s", sub, out)
	return ""
}

func labelDB(t *testing.T) string {
	t.Helper()
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "actions/monde")
	run(t, db, "label", "add", "retraite", "--asset", "cw8", "--account", "PEA Zephyr")
	return db
}

func TestPerfByLabel(t *testing.T) {
	db := labelDB(t)
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	out := runNet(t, db, "perf", "--label", "retraite", "--to", "2026-06-05")
	if !strings.Contains(out, "retraite") {
		t.Errorf("label name missing in output:\n%s", out)
	}
	if !strings.Contains(out, "inception") {
		t.Errorf("perf --label missing inception row:\n%s", out)
	}
}

func TestValueByLabel(t *testing.T) {
	db := labelDB(t)
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	out := runNet(t, db, "value", "--label", "retraite", "--at", "2026-06-05")
	// 10 × 560 = 5600, no cash (ByLabel has no cash)
	if !strings.Contains(out, "5600.00 EUR") {
		t.Errorf("value --label: expected 5600.00 EUR:\n%s", out)
	}
	if !strings.Contains(out, "retraite") {
		t.Errorf("label name missing in output:\n%s", out)
	}
}

func TestLabelAndScopeArgMutuallyExclusive(t *testing.T) {
	db := labelDB(t)
	if _, err := tryRun(t, db, "perf", "actions/monde", "--label", "retraite"); err == nil {
		t.Fatal("perf with both scope arg and --label should fail")
	}
	if _, err := tryRun(t, db, "value", "actions/monde", "--label", "retraite"); err == nil {
		t.Fatal("value with both scope arg and --label should fail")
	}
}

func TestLabelUnknownErrors(t *testing.T) {
	db := newDB(t)
	if _, err := tryRun(t, db, "perf", "--label", "nonexistent"); err == nil {
		t.Fatal("perf --label with unknown label should fail")
	}
	if _, err := tryRun(t, db, "value", "--label", "nonexistent"); err == nil {
		t.Fatal("value --label with unknown label should fail")
	}
}

func TestLabelWithExclude(t *testing.T) {
	db := labelDB(t)
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")

	// --label retraite --exclude cw8 → cw8 is excluded, so the labeled position vanishes
	out := runNet(t, db, "value", "--label", "retraite", "--exclude", "cw8", "--at", "2026-06-05")
	if strings.Contains(out, "5600") {
		t.Errorf("cw8 should be excluded:\n%s", out)
	}
}

// TestMergeCommandDifferentLedgers: merging two unrelated ledgers is refused.
func TestMergeCommandDifferentLedgers(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA")

	other := filepath.Join(t.TempDir(), "unrelated.fin")
	run(t, other, "init") // independent header id

	if _, err := tryRun(t, db, "merge", other); err == nil {
		t.Fatal("merging unrelated ledgers should fail")
	}
}

// TestBuyAutoCreatesAsset: asset buy on an unknown ticker creates it on the fly
// (offline → no Yahoo enrichment; ticker = ref).
func TestBuyAutoCreatesAsset(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")

	// NEWT does not exist yet - buy should create it and record the transaction.
	out := run(t, db, "asset", "buy", "NEWT", "50", "5000",
		"--account", "PEA Zephyr", "--group", "equities/test")
	if !strings.Contains(out, "created") {
		t.Errorf("asset buy did not report creation: %q", out)
	}
	if !strings.Contains(out, "buy") {
		t.Errorf("buy transaction line missing: %q", out)
	}

	list := run(t, db, "asset", "list")
	if !strings.Contains(list, "NEWT") {
		t.Errorf("NEWT missing from asset list after auto-creation:\n%s", list)
	}
	if !strings.Contains(list, "equities/test") {
		t.Errorf("group missing from asset list:\n%s", list)
	}
}

// TestBuyWithAlias: --alias on an on-the-fly buy makes the asset resolvable by it.
func TestBuyWithAlias(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")

	run(t, db, "asset", "buy", "CW8.PA", "10", "5500",
		"--account", "PEA Zephyr", "--alias", "cw8", "--group", "equities/world")

	// The alias resolves: a second buy by "cw8" must hit the same asset, not create another.
	out := run(t, db, "asset", "buy", "cw8", "5", "2800", "--account", "PEA Zephyr")
	if strings.Contains(out, "created") {
		t.Errorf("alias cw8 did not resolve - a duplicate asset was created:\n%s", out)
	}
	list := run(t, db, "asset", "list")
	if strings.Count(list, "security") != 1 {
		t.Errorf("expected exactly one asset after the alias-resolved buy:\n%s", list)
	}
	if !strings.Contains(list, "cw8") {
		t.Errorf("alias cw8 missing from asset list:\n%s", list)
	}
}

// TestSellDoesNotAutoCreate: asset sell on an unknown ticker must fail, not create.
func TestSellDoesNotAutoCreate(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")

	if _, err := tryRun(t, db, "asset", "sell", "GHOST", "10", "1000"); err == nil {
		t.Fatal("sell on unknown asset should fail, not auto-create")
	}
}

// TestBuyWithInlineLabels: --label flags tag the (account, asset) pair.
func TestBuyWithInlineLabels(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")

	run(t, db, "asset", "buy", "LBL", "10", "1000",
		"--account", "PEA Zephyr",
		"--label", "core", "--label", "retraite")

	out := run(t, db, "label", "list")
	if !strings.Contains(out, "core") {
		t.Errorf("label 'core' missing: %q", out)
	}
	if !strings.Contains(out, "retraite") {
		t.Errorf("label 'retraite' missing: %q", out)
	}

	// Repeated --label core must not error (ErrDuplicate is silently ignored).
	run(t, db, "asset", "buy", "LBL", "5", "600",
		"--account", "PEA Zephyr",
		"--label", "core")
}

// TestDividendAutoCreatesAsset: asset dividend on an unknown ticker creates the security.
func TestDividendAutoCreatesAsset(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")

	out := run(t, db, "asset", "dividend", "DIVT", "42.50", "--account", "PEA Zephyr")
	if !strings.Contains(out, "created") {
		t.Errorf("dividend did not auto-create asset: %q", out)
	}
	if !strings.Contains(out, "dividend") {
		t.Errorf("dividend transaction missing: %q", out)
	}
	list := run(t, db, "asset", "list")
	if !strings.Contains(list, "DIVT") {
		t.Errorf("DIVT missing from asset list:\n%s", list)
	}
}

// TestAssetSetWithLabel: --label on asset set tags the pair (no auto-create).
func TestAssetSetWithLabel(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "Patrimoine")
	run(t, db, "asset", "add", "Maison Lyon", "--kind", "property")

	run(t, db, "asset", "set", "Maison Lyon", "300000",
		"--account", "Patrimoine", "--label", "immo")

	out := run(t, db, "label", "list")
	if !strings.Contains(out, "immo") {
		t.Errorf("label 'immo' missing after asset set --label: %q", out)
	}
}

// TestExportCSV: `finador export` emits one CSV row per held asset.
func TestExportCSV(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8",
		"--name", "Amundi MSCI World", "--isin", "LU1681043599", "--group", "actions/monde")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01")
	// prime the price cache (online via the fake source), then export offline.
	runNet(t, db, "value", "--at", "2026-06-05")

	out := run(t, db, "export", "--at", "2026-06-05")
	// header, then the held position: 10 × 560 = 5600 gross ; base 5500 →
	// gain 100 → tax 17.20 → net 5582.80.
	if !strings.HasPrefix(out, "kind,ticker,name,isin,gross,net,currency,note\n") {
		t.Errorf("missing CSV header:\n%s", out)
	}
	if !strings.Contains(out, "security,CW8.PA,Amundi MSCI World,LU1681043599,5600.00,5582.80,EUR") {
		t.Errorf("asset row missing/incorrect:\n%s", out)
	}
}

// TestExportScoped: export accepts the same [scope]/--label/--exclude triple
// as the other read commands, for the CSV and the tree alike.
func TestExportScoped(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "account", "add", "Livret")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--name", "Amundi MSCI World", "--group", "actions")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01", "--account", "PEA Zephyr")
	run(t, db, "cash", "set", "Livret", "23000", "--at", "2026-06-01")
	runNet(t, db, "value", "--at", "2026-06-05") // prime the price cache

	// Scoped CSV: only the envelope's rows.
	out := run(t, db, "export", "PEA Zephyr", "--at", "2026-06-05")
	if !strings.Contains(out, "CW8.PA") || strings.Contains(out, "Livret") {
		t.Errorf("scoped export leaked foreign rows:\n%s", out)
	}
	// Scoped tree: one envelope only.
	out = run(t, db, "export", "PEA Zephyr", "--tree", "--at", "2026-06-05")
	if !strings.Contains(out, "PEA Zephyr") || strings.Contains(out, "Livret") {
		t.Errorf("scoped tree leaked foreign envelopes:\n%s", out)
	}
	// --exclude prunes an asset from the export.
	if out := run(t, db, "export", "--exclude", "cw8", "--at", "2026-06-05"); strings.Contains(out, "CW8.PA") {
		t.Errorf("--exclude inopérant:\n%s", out)
	}
}

// TestValueTree: value --tree renders the scoped envelope tree; it rejects
// the flags that only make sense on the flat table.
func TestValueTree(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "account", "add", "Livret")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--name", "Amundi MSCI World", "--group", "actions")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01", "--account", "PEA Zephyr")
	run(t, db, "cash", "set", "Livret", "23000", "--at", "2026-06-01")
	runNet(t, db, "value", "--at", "2026-06-05") // prime the price cache

	out := run(t, db, "value", "--tree", "--at", "2026-06-05")
	// PEA Zephyr holds a single security: a bare header now reveals the held
	// asset on an indented child instead of collapsing its name away.
	for _, want := range []string{"Holdings in EUR", "PEA Zephyr", "Amundi MSCI World", "Livret", "TOTAL"} {
		if !strings.Contains(out, want) {
			t.Errorf("value --tree: %q manquant dans:\n%s", want, out)
		}
	}
	if strings.Contains(out, "2026-06-05\n\n") {
		t.Errorf("stray blank line under the header:\n%s", out)
	}
	// Scoped: the other envelope disappears.
	if out := run(t, db, "value", "PEA Zephyr", "--tree", "--at", "2026-06-05"); strings.Contains(out, "Livret") {
		t.Errorf("scoped value --tree leaked foreign envelopes:\n%s", out)
	}
	// Incompatible flags error out.
	for _, bad := range [][]string{
		{"value", "--tree", "--gross"},
		{"value", "--tree", "--by", "account"},
		{"value", "--tree", "--what-if", "cw8=600"},
	} {
		if _, err := tryRun(t, db, bad...); err == nil {
			t.Fatalf("%v aurait dû échouer", bad)
		}
	}
}

// lineContaining returns the first output line containing needle.
func lineContaining(t *testing.T, out, needle string) string {
	t.Helper()
	for line := range strings.SplitSeq(out, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("no line containing %q in:\n%s", needle, out)
	return ""
}

// TestPerfTree: the tree shows an envelope row per account, an asset line
// with period returns, dashes for cash-only envelopes and for windows the
// line's history does not cover, and a TOTAL row.
func TestPerfTree(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia")
	run(t, db, "account", "add", "Livret")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--name", "Amundi MSCI World", "--group", "actions")
	run(t, db, "cash", "deposit", "CTO Meridia", "5000", "2026-06-01")
	run(t, db, "asset", "buy", "cw8", "2", "@550", "2026-06-02", "--account", "CTO Meridia")
	run(t, db, "cash", "set", "Livret", "23000", "--at", "2026-06-01")

	out := runNet(t, db, "perf", "--tree", "--to", "2026-06-05")
	for _, want := range []string{"CTO Meridia", "Amundi MSCI World", "Livret", "TOTAL", "GROSS", "NET", "1d", "3d", "7d", "1m", "3m", "ytd", "1y"} {
		if !strings.Contains(out, want) {
			t.Errorf("perf --tree: %q manquant dans:\n%s", want, out)
		}
	}
	// The GROSS column sits just before NET.
	if h := lineContaining(t, out, "GROSS"); !strings.Contains(h, "NET") || strings.Index(h, "GROSS") > strings.Index(h, "NET") {
		t.Errorf("GROSS must precede NET in the header: %q", h)
	}
	// CW8 bought 2026-06-02, evaluated 2026-06-05: the 1m and 3m windows
	// predate the pair's history → dashes on the asset line.
	if l := lineContaining(t, out, "Amundi"); strings.Count(l, " -") < 2 {
		t.Errorf("expected dashed long windows on the asset line: %q", l)
	}
	// Livret is cash-only: all seven period cells dashed.
	if l := lineContaining(t, out, "Livret"); strings.Count(l, " -") < 7 {
		t.Errorf("cash-only envelope must be dashed: %q", l)
	}
	// --from is incompatible with the fixed tree windows.
	if _, err := tryRunNet(t, db, "perf", "--tree", "--from", "2026-06-01"); err == nil {
		t.Fatal("perf --tree --from devrait échouer")
	}
}

// splitScript splits one emitted script line into argv, honoring the
// double-quoted (strconv.Quote) tokens writeScript produces.
func splitScript(t *testing.T, line string) []string {
	t.Helper()
	// A POSIX shell's word splitting, as far as the script uses it: blanks
	// separate words, '...' is literal, a backslash escapes one character.
	var args []string
	var word strings.Builder
	inWord := false
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case c == ' ':
			if inWord {
				args = append(args, word.String())
				word.Reset()
				inWord = false
			}
		case c == '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				t.Fatalf("unterminated quote in %q", line)
			}
			word.WriteString(line[i+1 : i+1+j])
			i += j + 1
			inWord = true
		case c == '\\' && i+1 < len(line):
			i++
			word.WriteByte(line[i])
			inWord = true
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		args = append(args, word.String())
	}
	return args
}

// TestExportScriptRoundTrip: replaying `export --script` into a fresh file
// rebuilds an equivalent portfolio (same accounts, assets, values, labels).
func TestExportScriptRoundTrip(t *testing.T) {
	db1 := newDB(t)
	run(t, db1, "config", "set", "risk-free", "2.4%")
	run(t, db1, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%", "--alias", "pea")
	run(t, db1, "account", "add", "Savings")
	run(t, db1, "asset", "add", "CW8.PA", "--alias", "cw8", "--name", "Amundi MSCI World",
		"--isin", "LU1681043599", "--group", "actions/monde")
	run(t, db1, "asset", "add", "Maison Familiale", "--kind", "property", "--group", "immo")
	run(t, db1, "cash", "deposit", "PEA Zephyr", "10000", "2026-01-10")
	run(t, db1, "asset", "buy", "cw8", "10", "5500", "2026-06-01", "--account", "PEA Zephyr", "--note", "premier achat")
	run(t, db1, "asset", "dividend", "cw8", "12.50", "2026-06-02", "--account", "PEA Zephyr")
	run(t, db1, "cash", "set", "Savings", "11250", "--at", "2026-06-01")
	run(t, db1, "asset", "set", "Maison Familiale", "450000", "--at", "2026-06-01", "--account", "Savings")
	run(t, db1, "label", "add", "retraite", "--account", "PEA Zephyr", "--asset", "cw8")

	script := run(t, db1, "export", "--script")

	db2 := filepath.Join(t.TempDir(), "rebuilt.fin")
	if !strings.Contains(script, "set -eu\n") || !strings.Contains(script, `fin() { finador --offline --db "$db" "$@"; }`) {
		t.Fatalf("the script does not pin its destination:\n%s", script)
	}
	for line := range strings.SplitSeq(script, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "fin ") {
			continue // the header: comments, set -eu, db=, the fin function
		}
		args := splitScript(t, line)
		run(t, db2, args[1:]...) // "fin init" included: db2 does not exist yet
	}

	// stripIDs blanks the random, regenerated id column of the list views, and
	// drops comment lines: `config get` opens on the file it read, and the two
	// copies are deliberately two different files.
	stripIDs := func(out string) string {
		var sb strings.Builder
		for line := range strings.SplitSeq(out, "\n") {
			if strings.HasPrefix(line, "#") {
				continue
			}
			if f := strings.Fields(line); len(f) > 1 && len(f[0]) > 20 {
				line = strings.TrimPrefix(line, f[0])
			}
			sb.WriteString(line + "\n")
		}
		return sb.String()
	}
	for _, probe := range [][]string{
		{"export", "--at", "2026-06-05"},
		{"value", "--at", "2026-06-05"},
		{"account", "list"},
		{"asset", "list"},
		{"config", "get"},
	} {
		got, want := stripIDs(run(t, db2, probe...)), stripIDs(run(t, db1, probe...))
		if got != want {
			t.Errorf("%v differs after replay:\n--- original ---\n%s--- rebuilt ---\n%s", probe, want, got)
		}
	}
	// labels carry regenerated ids: compare content, not the id column
	if out := run(t, db2, "label", "list"); !strings.Contains(out, "retraite") ||
		!strings.Contains(out, "Amundi MSCI World") {
		t.Errorf("label not rebuilt:\n%s", out)
	}
	// same number of ledger transactions (IDs differ, of course)
	if got, want := run(t, db2, "tx", "list"), run(t, db1, "tx", "list"); strings.Count(got, "\n") != strings.Count(want, "\n") {
		t.Errorf("tx count differs:\n%s\nvs\n%s", got, want)
	}
}

// TestAssetFilterOnReadCommands: --asset narrows value/perf/chart to one or
// more assets, compounded into a single figure, drops cash, and composes with
// a [scope] instead of replacing it.
func TestAssetFilterOnReadCommands(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "account", "add", "CTO Meridia")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--name", "World", "--group", "equities/world")
	run(t, db, "asset", "add", "AAPL", "--alias", "aapl", "--name", "Apple", "--group", "equities/us")
	run(t, db, "asset", "buy", "cw8", "10", "@100", "2026-01-05", "--account", "PEA Zephyr")
	run(t, db, "asset", "buy", "aapl", "10", "@50", "2026-01-05", "--account", "CTO Meridia")
	run(t, db, "cash", "set", "PEA Zephyr", "1000")

	// one asset: its value only, cash excluded, and the scope names it
	out := run(t, db, "value", "--asset", "cw8", "--gross")
	if !strings.Contains(out, "1000.00 EUR") || !strings.Contains(out, "World") {
		t.Errorf("value --asset cw8 should total the 10x100 position:\n%s", out)
	}
	if strings.Contains(out, "cash") {
		t.Errorf("an asset filter must exclude cash:\n%s", out)
	}
	// two assets: one compounded figure
	if out := run(t, db, "value", "--asset", "cw8,aapl", "--gross"); !strings.Contains(out, "1500.00 EUR") {
		t.Errorf("value --asset cw8,aapl should total both positions:\n%s", out)
	}
	// intersection with a [scope]: the CTO holds no CW8
	out = run(t, db, "value", "CTO Meridia", "--asset", "cw8", "--gross")
	if !strings.Contains(out, "TOTAL") || strings.Contains(out, "1000.00") {
		t.Errorf("--asset must intersect the [scope], not replace it:\n%s", out)
	}
	// perf takes it too, and Value()/Series() agree: the chart's last point is
	// the value of the same scope
	run(t, db, "perf", "--asset", "cw8")
	if out := run(t, db, "chart", "--asset", "cw8"); !strings.Contains(out, "last point: 1000.00 EUR") {
		t.Errorf("chart --asset cw8 should end on the figure value prints:\n%s", out)
	}
	// an unknown asset is an error naming the flag
	if out, err := tryRun(t, db, "value", "--asset", "nope"); err == nil || !strings.Contains(err.Error(), "--asset") {
		t.Errorf("--asset nope should fail on the flag: err=%v out=%q", err, out)
	}
}

// TestPluralAliases: the noun commands answer to their plural, and a plural
// flag name reaches its singular flag.
func TestPluralAliases(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	run(t, db, "asset", "buy", "cw8", "10", "@100", "2026-01-05")

	for _, args := range [][]string{
		{"accounts", "list"},
		{"assets", "list"},
		{"labels", "list"},
		{"txs", "list"},
		{"transactions", "list"},
		{"values", "--gross"},
		{"perfs"},
		{"charts"},
	} {
		if _, err := tryRun(t, db, args...); err != nil {
			t.Errorf("finador %s: %v", strings.Join(args, " "), err)
		}
	}
	if _, err := tryRun(t, db, "value", "--assets", "cw8", "--gross"); err != nil {
		t.Errorf("--assets should reach the --asset flag: %v", err)
	}
}

// TestInitCreatesTheDataDirectory: the default ledger lives in a directory a
// fresh machine does not have yet, so init must create it.
func TestInitCreatesTheDataDirectory(t *testing.T) {
	db := filepath.Join(t.TempDir(), "data", "finador", "finador.fin")
	run(t, db, "init")
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("init should have created %s: %v", db, err)
	}
}

// splitSource serves one instrument (ZBF) whose closes the test rewrites
// between passes, so a whole history can be restated the way a split does.
type splitSource struct {
	fakeSource
	closes []domain.PricePoint
}

func (s *splitSource) Daily(ctx context.Context, ref market.Ref, from domain.Date) (market.DailyData, error) {
	if ref.Symbol == "ZBF" {
		return market.DailyData{Currency: domain.EUR, Closes: s.closes}, nil
	}
	return s.fakeSource.Daily(ctx, ref, from)
}

func mustCLIDate(t *testing.T, s string) domain.Date {
	t.Helper()
	d, err := domain.ParseDate(s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// runWithSource runs finador online against a scripted market source.
func runWithSource(t *testing.T, db string, src market.Source, args ...string) string {
	t.Helper()
	t.Setenv("FINADOR_PASSWORD", "secret-de-test")
	var out bytes.Buffer
	cmd := cli.New(cli.WithSource(src))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"--db", db, "--no-keychain"}, args...))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("finador %s: %v\n%s", strings.Join(args, " "), err, out.String())
	}
	return out.String()
}

// TestRefreshPrintsTheSplitCommands: when the price source restates its
// history by a simple split ratio, `refresh` names the split and prints the
// exact commands that bring the ledger quantities back in line. The price
// series is split-adjusted over its whole history; the ledger is not, and
// only a ledger record can fix it.
func TestRefreshPrintsTheSplitCommands(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia")
	run(t, db, "asset", "add", "ZBF", "--alias", "zbf", "--group", "equities")
	run(t, db, "asset", "buy", "zbf", "10", "@400", "2026-05-15", "--account", "CTO Meridia")

	// First pass caches the pre-split closes.
	src := &splitSource{closes: []domain.PricePoint{
		{Date: mustCLIDate(t, "2026-05-18"), Close: 404},
		{Date: mustCLIDate(t, "2026-05-19"), Close: 408},
	}}
	runWithSource(t, db, src, "refresh")

	// Second pass: a 4:1 split, every close divided by four.
	src.closes = []domain.PricePoint{
		{Date: mustCLIDate(t, "2026-05-18"), Close: 101},
		{Date: mustCLIDate(t, "2026-05-19"), Close: 102},
		{Date: mustCLIDate(t, "2026-05-20"), Close: 103},
	}
	out := runWithSource(t, db, src, "refresh")
	for _, want := range []string{"restated", "4:1 split", "finador tx edit", "--qty 40"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing from the refresh report:\n%s", want, out)
		}
	}
}

// TestExportScriptRebuildsFeesNotesAndDefaultAccount: an account-level fee,
// the notes of both kinds of statement and a default-account set by id all
// survive the rebuild.
func TestExportScriptRebuildsFeesNotesAndDefaultAccount(t *testing.T) {
	db1 := newDB(t)
	run(t, db1, "account", "add", "CTO Meridia")
	run(t, db1, "asset", "add", "Maison Familiale", "--kind", "property")
	id := strings.Fields(run(t, db1, "account", "list"))
	var accID string
	for _, f := range id {
		if len(f) > 20 {
			accID = f
		}
	}
	run(t, db1, "config", "set", "default-account", accID)
	run(t, db1, "cash", "fee", "CTO Meridia", "12.50", "2026-03-31", "--note", "custody")
	run(t, db1, "cash", "set", "CTO Meridia", "1000", "--at", "2026-03-31", "--note", "from the PDF")
	run(t, db1, "asset", "set", "Maison Familiale", "450000", "--at", "2026-03-31", "--note", "estimate $(x)")
	script := run(t, db1, "export", "--script")

	db2 := filepath.Join(t.TempDir(), "rebuilt.fin")
	for line := range strings.SplitSeq(script, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "fin ") {
			run(t, db2, splitScript(t, line)[1:]...)
		}
	}
	txs := run(t, db2, "tx", "list")
	for _, want := range []string{"custody", "from the PDF", "estimate $(x)", "12.5"} {
		if !strings.Contains(txs, want) {
			t.Errorf("rebuilt ledger lost %q:\n%s", want, txs)
		}
	}
	if got := strings.TrimSpace(run(t, db2, "config", "get", "default-account")); !strings.Contains(got, "CTO Meridia") {
		t.Errorf("default-account rebuilt as %q, want the account's name", got)
	}
}

func TestWriteValidation(t *testing.T) {
	db := newDB(t)
	run(t, db, "account", "add", "Livret A")
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8")
	run(t, db, "asset", "add", "Appart Lyon", "--kind", "property")

	// Negative amounts are rejected on statements, flows and trades.
	for _, args := range [][]string{
		{"cash", "set", "--", "Livret A", "-5000"},
		{"asset", "set", "--account", "Livret A", "--", "Appart Lyon", "-100000"},
		{"cash", "deposit", "--", "Livret A", "-100"},
		{"cash", "withdraw", "--", "Livret A", "-100"},
		{"cash", "fee", "--", "Livret A", "-10"},
		{"asset", "dividend", "--account", "PEA Zephyr", "--", "cw8", "-50"},
		{"asset", "fee", "--account", "PEA Zephyr", "--", "cw8", "-5"},
		{"asset", "sell", "--account", "PEA Zephyr", "--", "cw8", "-2", "@500"},
		{"asset", "buy", "--account", "PEA Zephyr", "--", "cw8", "2", "-500"},
	} {
		if _, err := tryRun(t, db, args...); err == nil {
			t.Errorf("expected error for %v, got nil", args)
		}
	}

	// Zero amounts remain valid (closing a property, zero cash balance, free shares).
	run(t, db, "cash", "set", "Livret A", "0")
	run(t, db, "asset", "set", "Appart Lyon", "0", "--account", "Livret A")
	depOut := run(t, db, "cash", "deposit", "Livret A", "1000", "2026-01-05")
	depID := strings.Trim(strings.Fields(depOut)[0], "[]")
	buyOut := run(t, db, "asset", "buy", "cw8", "10", "0", "2026-01-10", "--account", "PEA Zephyr")
	buyID := strings.Trim(strings.Fields(buyOut)[0], "[]")
	stmtOut := run(t, db, "asset", "set", "cw8", "5000", "--account", "PEA Zephyr", "--at", "2026-01-15")
	stmtID := strings.Trim(strings.Fields(stmtOut)[0], "[]")

	// tx edit enforces the same invariants as creation, excluding the replaced tx
	// from CheckSecurityStatement.
	for _, args := range [][]string{
		{"tx", "edit", buyID, "--qty", "0"},
		{"tx", "edit", buyID, "--qty", "-1"},
		{"tx", "edit", buyID, "--total", "-100"},
		{"tx", "edit", depID, "--kind", "buy", "--qty", "1"},
		{"tx", "edit", depID, "--kind", "dividend"},
		{"tx", "edit", buyID, "--kind", "statement"},
		{"tx", "edit", stmtID, "--date", "2026-01-05"},
	} {
		if _, err := tryRun(t, db, args...); err == nil {
			t.Errorf("expected error for %v, got nil", args)
		}
	}

	// Valid edits still pass (zero amount on a buy, updated amount on a security statement).
	run(t, db, "tx", "edit", buyID, "--total", "0")
	run(t, db, "tx", "edit", stmtID, "--total", "5200")
}
