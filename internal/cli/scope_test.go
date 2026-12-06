package cli_test

import (
	"strings"
	"testing"
)

// accountScopeDB builds a two-envelope book: one group held in both, one
// group and some cash held in only one - enough to tell an envelope, a
// group and their intersection apart.
func accountScopeDB(t *testing.T) string {
	t.Helper()
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "PEA Zephyr", "--tax", "gains:17.2%")
	run(t, db, "account", "add", "CTO Meridia", "--tax", "gains:30%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "equities/world")
	run(t, db, "asset", "add", "GTWR", "--alias", "gtwr", "--group", "bonds")
	run(t, db, "cash", "deposit", "PEA Zephyr", "5000", "2026-01-10")
	run(t, db, "asset", "buy", "cw8", "10", "@550", "2026-06-01", "--account", "PEA Zephyr")
	run(t, db, "asset", "buy", "gtwr", "4", "@100", "2026-06-01", "--account", "PEA Zephyr")
	run(t, db, "asset", "buy", "cw8", "2", "@550", "2026-06-01", "--account", "CTO Meridia")
	return db
}

// TestScopeAccountFlagMatchesPositional: `--account X` selects exactly what
// the positional envelope scope selects, on every command that shares
// resolveScope.
func TestScopeAccountFlagMatchesPositional(t *testing.T) {
	db := accountScopeDB(t)
	cases := []struct {
		name string
		args []string
	}{
		{"value", []string{"value", "--at", "2026-06-05"}},
		{"value --tree", []string{"value", "--tree", "--at", "2026-06-05"}},
		{"perf", []string{"perf", "--to", "2026-06-05"}},
		{"chart", []string{"chart", "--to", "2026-06-05"}},
		{"export", []string{"export", "--at", "2026-06-05"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			positional := run(t, db, append(append([]string{}, tc.args...), "PEA Zephyr")...)
			flagged := run(t, db, append(append([]string{}, tc.args...), "--account", "PEA Zephyr")...)
			if positional != flagged {
				t.Errorf("--account differs from the positional scope:\n%s\n---\n%s", positional, flagged)
			}
			if !strings.Contains(flagged, "PEA Zephyr") {
				t.Errorf("scope label missing:\n%s", flagged)
			}
		})
	}
}

// TestScopeAccountIntersectsGroup: an envelope plus a group reference is
// their intersection - the group's assets held in that envelope, without the
// envelope's cash and without the same group held elsewhere.
func TestScopeAccountIntersectsGroup(t *testing.T) {
	db := accountScopeDB(t)
	cases := []struct {
		name  string
		args  []string
		want  []string
		avoid []string
	}{
		{
			name:  "envelope alone holds everything it has",
			args:  []string{"value", "--account", "PEA Zephyr", "--at", "2026-06-05"},
			want:  []string{"PEA Zephyr", "10900.00 EUR"}, // 5500 + 400 + 5000 of cash
			avoid: []string{"›"},
		},
		{
			name:  "envelope ∩ group: no cash, no other envelope",
			args:  []string{"value", "--account", "PEA Zephyr", "equities", "--at", "2026-06-05"},
			want:  []string{"PEA Zephyr › equities", "5500.00 EUR"},
			avoid: []string{"cash"},
		},
		{
			name:  "the group alone spans both envelopes",
			args:  []string{"value", "equities", "--at", "2026-06-05"},
			want:  []string{"6600.00 EUR"}, // 10 + 2 shares at 550
			avoid: []string{"cash"},
		},
		{
			name: "--asset composes with --account",
			args: []string{"value", "--account", "PEA Zephyr", "--asset", "gtwr", "--at", "2026-06-05"},
			want: []string{"PEA Zephyr › GTWR", "400.00 EUR"},
		},
		{
			name: "--exclude composes with --account",
			args: []string{"value", "--account", "PEA Zephyr", "--exclude", "cw8", "--at", "2026-06-05"},
			want: []string{"excluding cw8", "5400.00 EUR"}, // 400 + 5000 of cash
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := run(t, db, tc.args...)
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("%q missing from:\n%s", want, out)
				}
			}
			for _, avoid := range tc.avoid {
				if strings.Contains(out, avoid) {
					t.Errorf("%q should not appear in:\n%s", avoid, out)
				}
			}
		})
	}
}

// TestScopeAccountLabelIntersection: --account narrows a label to one
// envelope, like it narrows a group.
func TestScopeAccountLabelIntersection(t *testing.T) {
	db := accountScopeDB(t)
	run(t, db, "label", "add", "retraite", "--account", "PEA Zephyr", "--asset", "cw8")
	run(t, db, "label", "add", "retraite", "--account", "CTO Meridia", "--asset", "cw8")

	if out := run(t, db, "value", "--label", "retraite", "--at", "2026-06-05"); !strings.Contains(out, "6600.00 EUR") {
		t.Errorf("label across both envelopes:\n%s", out)
	}
	out := run(t, db, "value", "--account", "CTO Meridia", "--label", "retraite", "--at", "2026-06-05")
	for _, want := range []string{"CTO Meridia › retraite", "1100.00 EUR"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q missing from:\n%s", want, out)
		}
	}
}

// TestScopeAccountErrors: --account names an envelope and only an envelope,
// and never silently falls back to a group or an asset.
func TestScopeAccountErrors(t *testing.T) {
	db := accountScopeDB(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"asset reference", []string{"--account", "cw8"}, `--account: account "cw8": not found`},
		{"group reference", []string{"--account", "equities"}, `--account: account "equities": not found`},
		{"unknown reference", []string{"--account", "Livret Nimbus"}, "--account: account"},
		{"second envelope", []string{"--account", "PEA Zephyr", "CTO Meridia"}, "conflict"},
		{"an asset scope", []string{"--account", "PEA Zephyr", "cw8"}, "conflict"},
		{"unknown scope", []string{"--account", "PEA Zephyr", "nimporte"}, "unknown scope"},
	}
	for _, cmd := range []string{"value", "perf", "chart", "export"} {
		for _, tc := range cases {
			t.Run(cmd+"/"+tc.name, func(t *testing.T) {
				out, err := tryRun(t, db, append([]string{cmd}, tc.args...)...)
				if err == nil {
					t.Fatalf("%s %v should have failed:\n%s", cmd, tc.args, out)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("error %q should mention %q", err, tc.want)
				}
			})
		}
	}
	// --script dumps the whole book: it takes no scope at all.
	if _, err := tryRun(t, db, "export", "--script", "--account", "PEA Zephyr"); err == nil {
		t.Error("export --script --account should have failed")
	}
}

// TestScopeAccountGroupTreeKeepsGroupNarrowing verifies that tree views of an
// envelope-group intersection do not leak the envelope's cash or other groups
// back into the envelope row's net value or returns.
func TestScopeAccountGroupTreeKeepsGroupNarrowing(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia", "--tax", "value:20%")
	run(t, db, "asset", "add", "EQ1", "--group", "equities/world")
	run(t, db, "asset", "add", "BD1", "--group", "bonds/gov")
	run(t, db, "asset", "buy", "EQ1", "10", "1000", "2026-01-01", "--account", "CTO Meridia")
	run(t, db, "asset", "set", "EQ1", "1100", "--at", "2026-01-10", "--account", "CTO Meridia")
	run(t, db, "asset", "buy", "BD1", "10", "5000", "2026-01-01", "--account", "CTO Meridia")
	run(t, db, "cash", "set", "CTO Meridia", "10000", "--at", "2026-01-01")

	perfOut := run(t, db, "perf", "--account", "CTO Meridia", "equities", "--tree", "--to", "2026-01-10")
	// The envelope row must match the equities subset (gross 1100, net 880, 1d +10.00%),
	// never the whole account (gross 16100, net 12880, 1d +0.62%).
	var envLine string
	for _, line := range strings.Split(perfOut, "\n") {
		if strings.HasPrefix(line, "CTO Meridia  ") {
			envLine = line
			break
		}
	}
	if envLine == "" {
		t.Fatalf("envelope line missing from perf --tree:\n%s", perfOut)
	}
	for _, want := range []string{"+10.00%", "1100", "880"} {
		if !strings.Contains(envLine, want) {
			t.Errorf("perf --tree envelope line %q missing %q:\n%s", envLine, want, perfOut)
		}
	}
	if strings.Contains(envLine, "12880") {
		t.Errorf("perf --tree envelope line leaked full-account net:\n%s", perfOut)
	}

	valOut := run(t, db, "value", "--account", "CTO Meridia", "equities", "--tree", "--at", "2026-01-10")
	for _, want := range []string{"CTO Meridia", "EQ1", "1100", "880"} {
		if !strings.Contains(valOut, want) {
			t.Errorf("value --tree output missing %q:\n%s", want, valOut)
		}
	}
	for _, avoid := range []string{"BD1", "cash", "12880"} {
		if strings.Contains(valOut, avoid) {
			t.Errorf("value --tree output should not contain %q:\n%s", avoid, valOut)
		}
	}
}

// TestNarrowedScopeSaysTheEnvelopeTaxIsNotDefined: an envelope's latent tax
// is a property of the WHOLE envelope, so --exclude and --asset cannot report
// it - they take positions out of the value and nothing out of the
// contribution basis, which read as 0 EUR of tax on a position sitting on a
// gain. The narrowed scope shows the per-position tax instead, and says so.
func TestNarrowedScopeSaysTheEnvelopeTaxIsNotDefined(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	db := newDB(t)
	run(t, db, "account", "add", "CTO Meridia", "--tax", "gains:31.4%")
	run(t, db, "asset", "add", "CW8.PA", "--alias", "cw8", "--group", "equities/world")
	run(t, db, "asset", "add", "GTWR", "--alias", "gtwr", "--group", "bonds")
	run(t, db, "asset", "buy", "cw8", "10", "@100", "2026-01-05", "--account", "CTO Meridia")
	run(t, db, "asset", "buy", "gtwr", "10", "@100", "2026-01-05", "--account", "CTO Meridia")

	whole := run(t, db, "value", "--at", "2026-06-02", "--what-if", "cw8=200", "--what-if", "gtwr=200")
	for _, want := range []string{"4000.00 EUR", "628.00 EUR"} { // 2000 of gain at 31.4%
		if !strings.Contains(whole, want) {
			t.Errorf("%q missing from the whole-portfolio value:\n%s", want, whole)
		}
	}
	if strings.Contains(whole, "per position") {
		t.Errorf("a whole scope must not carry the narrowing note:\n%s", whole)
	}

	for _, args := range [][]string{
		{"value", "--at", "2026-06-02", "--what-if", "cw8=200", "--exclude", "gtwr"},
		{"value", "--at", "2026-06-02", "--what-if", "cw8=200", "--asset", "cw8"},
	} {
		out := run(t, db, args...)
		if !strings.Contains(out, "2000.00 EUR") {
			t.Errorf("%v: the narrowed gross is wrong:\n%s", args, out)
		}
		if !strings.Contains(out, "314.00 EUR") {
			t.Errorf("%v: expected the per-position tax of 314.00 EUR:\n%s", args, out)
		}
		if !strings.Contains(out, "per position") {
			t.Errorf("%v: the narrowing is not explained:\n%s", args, out)
		}
	}
}
