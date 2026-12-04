package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finador/internal/domain"
)

func tmpPath(t *testing.T) string {
	t.Helper()
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir()) // keep the market sidecar out of the real cache dir
	return filepath.Join(t.TempDir(), "test.fin")
}

func TestCreateOpenRoundTrip(t *testing.T) {
	path := tmpPath(t)
	f, err := Create(path, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Book.AddAccount(&domain.Account{ID: "pea", Name: "PEA", Currency: domain.EUR}); err != nil {
		t.Fatal(err)
	}
	f.Book.Add(domain.Transaction{Account: "pea", Kind: domain.Deposit})
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	back, err := Open(path, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Book.Accounts) != 1 || back.Book.Accounts[0].Name != "PEA" || len(back.Book.Transactions) != 1 {
		t.Fatalf("content lost: %+v", back.Book)
	}
	// Every record carries a parseable RFC3339Nano timestamp (format v3).
	if len(back.entries) == 0 {
		t.Fatal("no entries decoded")
	}
	for i, e := range back.entries {
		if e.rec.Ts == "" {
			t.Fatalf("record %d has no ts", i)
		}
		if _, err := time.Parse(time.RFC3339Nano, e.rec.Ts); err != nil {
			t.Fatalf("record %d ts %q not RFC3339Nano: %v", i, e.rec.Ts, err)
		}
	}
}

func TestAppendKeepsPrefixByteStable(t *testing.T) {
	path := tmpPath(t)
	f, _ := Create(path, "pw")
	_ = f.Book.AddAccount(&domain.Account{ID: "pea", Name: "PEA", Currency: domain.EUR})
	f.Book.Add(domain.Transaction{Account: "pea", Kind: domain.Deposit})
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	prefixLines := strings.Split(strings.TrimRight(string(before), "\n"), "\n")
	keep := strings.Join(prefixLines[:len(prefixLines)-1], "\n") // header + records, drop head

	f.Book.Add(domain.Transaction{Account: "pea", Kind: domain.Deposit})
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(after), keep+"\n") {
		t.Fatal("appending a transaction rewrote the existing record lines (prefix not byte-stable)")
	}
}

func TestWrongPassword(t *testing.T) {
	path := tmpPath(t)
	if _, err := Create(path, "bon"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, "mauvais"); !errors.Is(err, domain.ErrBadPassword) {
		t.Fatalf("expected ErrBadPassword, got %v", err)
	}
}

func TestTamperedFile(t *testing.T) {
	path := tmpPath(t)
	f, _ := Create(path, "s3cret")
	_ = f.Book.AddAccount(&domain.Account{ID: "pea", Name: "PEA", Currency: domain.EUR})
	_ = f.Save()
	raw, _ := os.ReadFile(path)
	raw[len(raw)-2] ^= 0xFF // flip a byte in the head line
	_ = os.WriteFile(path, raw, 0o600)
	if _, err := Open(path, "s3cret"); !errors.Is(err, domain.ErrBadPassword) {
		t.Fatalf("expected ErrBadPassword, got %v", err)
	}
}

func TestNotAFinadorFile(t *testing.T) {
	path := tmpPath(t)
	_ = os.WriteFile(path, []byte("PK\x03\x04 not finador\nx\n"), 0o600)
	if _, err := Open(path, "s3cret"); err == nil || !strings.Contains(err.Error(), "finador") {
		t.Fatalf("expected format error, got %v", err)
	}
}

func TestCreateRefusesExisting(t *testing.T) {
	path := tmpPath(t)
	if _, err := Create(path, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(path, "b"); err == nil {
		t.Fatal("Create should refuse to overwrite")
	}
}

func TestConcurrentWriteRejected(t *testing.T) {
	path := tmpPath(t)
	f1, _ := Create(path, "pw")
	f2, err := Open(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	_ = f1.Book.AddAccount(&domain.Account{ID: "a", Name: "A", Currency: domain.EUR})
	if err := f1.Save(); err != nil { // bumps mtime/size on disk
		t.Fatal(err)
	}
	_ = f2.Book.AddAccount(&domain.Account{ID: "b", Name: "B", Currency: domain.EUR})
	if err := f2.Save(); !errors.Is(err, ErrConcurrent) {
		t.Fatalf("expected ErrConcurrent, got %v", err)
	}
}

func TestCompactDropsDeadRecords(t *testing.T) {
	path := tmpPath(t)
	f, _ := Create(path, "pw")
	_ = f.Book.AddAccount(&domain.Account{ID: "pea", Name: "PEA", Currency: domain.EUR})
	t1 := f.Book.Add(domain.Transaction{Account: "pea", Kind: domain.Deposit})
	f.Book.Add(domain.Transaction{Account: "pea", Kind: domain.Deposit})
	_ = f.Save()
	_ = f.Book.RemoveTx(t1.ID) // tombstone
	_ = f.Save()

	bigger, _ := os.ReadFile(path)
	linesBefore := strings.Count(string(bigger), "\n")

	if err := f.Compact(); err != nil {
		t.Fatal(err)
	}
	smaller, _ := os.ReadFile(path)
	if strings.Count(string(smaller), "\n") >= linesBefore {
		t.Fatal("compaction did not shrink the log")
	}
	back, err := Open(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Book.Transactions) != 1 || len(back.Book.Accounts) != 1 {
		t.Fatalf("compacted book differs: %+v", back.Book)
	}
}

func TestConcurrentCreatesHaveOneWinner(t *testing.T) {
	path := tmpPath(t)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := Create(path, "pw")
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatalf("want exactly one successful creation, got %v and %v", a, b)
	}
}

func TestStaleFileCannotReplaceChangedOrRemovedLedger(t *testing.T) {
	for _, op := range []string{"save", "compact"} {
		for _, change := range []string{"delete", "replace with same size and mtime"} {
			t.Run(op+"/"+change, func(t *testing.T) {
				f, other := twoCopies(t, "pw")
				// Compact reseals the other copy, giving a valid different log of the same size.
				if err := other.Compact(); err != nil {
					t.Fatal(err)
				}
				if change == "delete" {
					if err := os.Remove(f.Path); err != nil {
						t.Fatal(err)
					}
				} else {
					info, err := os.Stat(f.Path)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(other.Path, f.Path); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(f.Path, info.ModTime(), info.ModTime()); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				if op == "save" {
					f.Book.Config["note"] = "stale"
					err = f.Save()
				} else {
					err = f.Compact()
				}
				if !errors.Is(err, ErrConcurrent) {
					t.Errorf("stale %s returned %v", op, err)
				}
			})
		}
	}
}

func TestSaveWithoutChangesPreservesLedgerAndBackup(t *testing.T) {
	path := tmpPath(t)
	f, err := Create(path, "pw")
	if err != nil {
		t.Fatal(err)
	}
	f.Book.Config["note"] = "saved"
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][]byte{path: before, path + ".bak": backup} {
		got, err := os.ReadFile(name)
		if err != nil || string(got) != string(want) {
			t.Errorf("no-op save changed %s (read error %v)", filepath.Base(name), err)
		}
	}
}

func TestCompactKeepsMarketCacheInMemory(t *testing.T) {
	f, err := Create(tmpPath(t), "pw")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	f.Book.Market.SpotAt = now
	if err := f.Compact(); err != nil {
		t.Fatal(err)
	}
	if !f.Book.Market.SpotAt.Equal(now) {
		t.Error("compacting the ledger dropped its open market cache")
	}
}

func TestConcurrentSidecarWritesInstallWholeFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "market.cache")
	start := make(chan struct{})
	done := make(chan error, 8)
	for i := range cap(done) {
		go func() {
			payload := strings.Repeat(string(rune('a'+i)), 128*1024)
			<-start
			done <- atomicWrite(path, []byte(payload), false)
		}()
	}
	close(start)
	for range cap(done) {
		if err := <-done; err != nil {
			t.Errorf("concurrent atomic write: %v", err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil || len(got) != 128*1024 || string(got) != strings.Repeat(string(got[0]), len(got)) {
		t.Errorf("concurrent writes left a partial sidecar: size %d, error %v", len(got), err)
	}
}
