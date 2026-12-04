package remote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBackend is an in-memory Backend for tests. It tracks a content blob and a
// monotonic SHA counter, can be put offline, and can simulate a concurrent
// remote change (advancing the SHA so the next Push sees a stale base).
type fakeBackend struct {
	mu        sync.Mutex
	data      []byte
	sha       Version // "" means the remote has no file yet
	counter   int
	offline   bool
	fetches   int
	pushes    int
	authError bool
	onPush    func() // called inside Push, before it mutates: lets a test observe on-disk state mid-push
}

func (f *fakeBackend) Describe() string { return "fake:remote" }

func (f *fakeBackend) CheckAccess(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.offline {
		return ErrOffline
	}
	if f.authError {
		return ErrRemoteAuth
	}
	return nil
}

func (f *fakeBackend) nextSHA() Version {
	f.counter++
	return Version(fmt.Sprintf("sha%d", f.counter))
}

func (f *fakeBackend) Fetch(ctx context.Context) ([]byte, Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetches++
	if f.offline {
		return nil, "", ErrOffline
	}
	if f.authError {
		return nil, "", ErrRemoteAuth
	}
	if f.sha == "" {
		return nil, "", ErrRemoteMissing
	}
	out := make([]byte, len(f.data))
	copy(out, f.data)
	return out, f.sha, nil
}

func (f *fakeBackend) Push(ctx context.Context, data []byte, base Version, message string) (Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushes++
	if f.onPush != nil {
		f.onPush()
	}
	if f.offline {
		return "", ErrOffline
	}
	if f.authError {
		return "", ErrRemoteAuth
	}
	if base != f.sha {
		return "", ErrRemoteConflict
	}
	f.data = make([]byte, len(data))
	copy(f.data, data)
	f.sha = f.nextSHA()
	return f.sha, nil
}

// concurrentChange simulates another machine pushing to the remote: it sets new
// content and advances the SHA, so a Push with the old base will conflict.
func (f *fakeBackend) concurrentChange(content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data = []byte(content)
	f.sha = f.nextSHA()
}

// mergeMarker is appended by the stub MergeFunc so tests can assert it ran.
const mergeMarker = "\n<merged>"

// stubMerge reads the remote temp file and the local copy, then writes a
// deterministic merged result (local + remote + marker) back to the local copy.
// It records each invocation.
type stubMerge struct {
	calls int
}

func (m *stubMerge) fn(localPath, remotePath string) error {
	m.calls++
	local, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	remote, err := os.ReadFile(remotePath)
	if err != nil {
		return err
	}
	merged := string(local) + "|" + string(remote) + mergeMarker
	return os.WriteFile(localPath, []byte(merged), 0o600)
}

// failMerge always errors, to prove conflict paths surface merge failures.
func failMerge(localPath, remotePath string) error {
	return errors.New("boom")
}

// newSyncer builds a Syncer with a controllable clock for a test.
func newSyncer(t *testing.T, b Backend, clk *time.Time) *Syncer {
	t.Helper()
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	gh := GitHub{Owner: "alice", Repo: "data", Path: "portfolio.fin", Branch: "main"}
	s, err := NewSyncer(b, gh, time.Hour)
	if err != nil {
		t.Fatalf("NewSyncer: %v", err)
	}
	s.clock = func() time.Time { return *clk }
	return s
}

func readCopy(t *testing.T, s *Syncer) string {
	t.Helper()
	data, err := os.ReadFile(s.WorkingCopy())
	if err != nil {
		t.Fatalf("read working copy: %v", err)
	}
	return string(data)
}

func writeCopy(t *testing.T, s *Syncer, content string) {
	t.Helper()
	if err := atomicWrite(s.WorkingCopy(), []byte(content)); err != nil {
		t.Fatalf("write working copy: %v", err)
	}
}

// --- hashKey ---

func TestHashKeyStableAndDistinct(t *testing.T) {
	a := GitHub{Owner: "alice", Repo: "data", Path: "portfolio.fin"}
	b := GitHub{Owner: "alice", Repo: "data", Path: "other.fin"}
	aCopy := GitHub{Owner: "alice", Repo: "data", Path: "portfolio.fin"}
	if hashKey(a) != hashKey(aCopy) {
		t.Fatal("hashKey not stable")
	}
	if hashKey(a) == hashKey(b) {
		t.Fatal("hashKey not distinct for different paths")
	}
	if len(hashKey(a)) != 32 { // first 16 bytes, hex-encoded
		t.Fatalf("hashKey length = %d, want 32", len(hashKey(a)))
	}
}

// --- Fresh read uses cache ---

func TestForReadFreshUsesCache(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{}
	s := newSyncer(t, b, &now)

	// Seed a clean copy with a recent LastPull → not stale.
	writeCopy(t, s, "local content")
	if err := s.saveState(state{SHA: "sha1", LastPull: now, Synced: digest([]byte("local content"))}); err != nil {
		t.Fatal(err)
	}

	warnings, err := s.ForRead(context.Background())
	if err != nil {
		t.Fatalf("ForRead: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if b.fetches != 0 {
		t.Fatalf("expected no Fetch, got %d", b.fetches)
	}
	if got := readCopy(t, s); got != "local content" {
		t.Fatalf("copy changed: %q", got)
	}
}

// --- Stale read pulls ---

func TestForReadStalePulls(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote content"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "old local")
	old := now.Add(-2 * time.Hour) // older than readPullAfter (1h)
	if err := s.saveState(state{SHA: "shaOld", LastPull: old, Synced: digest([]byte("old local"))}); err != nil {
		t.Fatal(err)
	}

	warnings, err := s.ForRead(context.Background())
	if err != nil {
		t.Fatalf("ForRead: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if b.fetches != 1 {
		t.Fatalf("expected 1 Fetch, got %d", b.fetches)
	}
	if got := readCopy(t, s); got != "remote content" {
		t.Fatalf("copy not refreshed: %q", got)
	}
	st, _ := s.loadState()
	if st.SHA != "shaR" {
		t.Fatalf("sha not updated: %q", st.SHA)
	}
	if !st.LastPull.Equal(now) {
		t.Fatalf("lastPull not updated: %v", st.LastPull)
	}
}

// --- Write: pull-before then push-after ---

// DATA SAFETY (crash window): the dirty flag must be persisted to disk BEFORE
// the network push, not only after. A crash mid-push (which can take seconds)
// must not leave Dirty=false on disk, or the next read would pull and clobber
// the unpushed working copy. We observe the on-disk state from inside Push.
func TestDirtyPersistedBeforePush(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote base"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	writeCopy(t, s, "mutated content")

	var dirtyAtPushTime bool
	b.onPush = func() {
		st, _ := s.loadState()
		dirtyAtPushTime = st.Dirty
	}
	if _, err := s.AfterWrite(context.Background(), "finador: add", (&stubMerge{}).fn); err != nil {
		t.Fatalf("AfterWrite: %v", err)
	}
	if !dirtyAtPushTime {
		t.Fatal("state was not marked Dirty on disk before the network push: a crash mid-push would lose the working copy")
	}
	st, _ := s.loadState()
	if st.Dirty {
		t.Fatal("expected dirty=false after a successful push")
	}
}

func TestForWriteThenAfterWrite(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote base"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	// ForWrite on a clean state pulls a fresh base.
	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	if got := readCopy(t, s); got != "remote base" {
		t.Fatalf("copy not pulled before write: %q", got)
	}

	// Caller mutates the working copy.
	writeCopy(t, s, "mutated content")

	warnings, err := s.AfterWrite(context.Background(), "finador: add (now)", (&stubMerge{}).fn)
	if err != nil {
		t.Fatalf("AfterWrite: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	b.mu.Lock()
	remote := string(b.data)
	b.mu.Unlock()
	if remote != "mutated content" {
		t.Fatalf("remote not updated: %q", remote)
	}
	st, _ := s.loadState()
	if st.Dirty {
		t.Fatal("expected dirty=false after push")
	}
}

// --- Conflict on push routes through merge then re-pushes ---

func TestAfterWriteConflictMergesAndRepushes(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote base"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	writeCopy(t, s, "my local edit")

	// Another machine pushes between ForWrite and AfterWrite.
	b.concurrentChange("their remote edit")

	m := &stubMerge{}
	warnings, err := s.AfterWrite(context.Background(), "finador: add", m.fn)
	if err != nil {
		t.Fatalf("AfterWrite: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if m.calls != 1 {
		t.Fatalf("expected merge to run once, got %d", m.calls)
	}

	b.mu.Lock()
	remote := string(b.data)
	b.mu.Unlock()
	want := "my local edit|their remote edit" + mergeMarker
	if remote != want {
		t.Fatalf("merged content not landed.\n got: %q\nwant: %q", remote, want)
	}
	st, _ := s.loadState()
	if st.Dirty {
		t.Fatal("expected dirty=false after merged re-push")
	}
}

// --- Conflict with no merge func is an error (data-safety) ---

func TestAfterWriteConflictNoMergeErrors(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("base"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	if _, err := s.ForWrite(context.Background(), nil); err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	writeCopy(t, s, "local")
	b.concurrentChange("remote moved")

	if _, err := s.AfterWrite(context.Background(), "msg", nil); err == nil {
		t.Fatal("expected an error when conflicting with no merge func")
	}
}

// --- Offline read uses the copy with a warning ---

func TestForReadOfflineUsesCopy(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{offline: true}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "stale local")
	old := now.Add(-2 * time.Hour)
	if err := s.saveState(state{SHA: "shaOld", LastPull: old, Synced: digest([]byte("stale local"))}); err != nil {
		t.Fatal(err)
	}

	warnings, err := s.ForRead(context.Background())
	if err != nil {
		t.Fatalf("ForRead offline: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "local copy") {
		t.Fatalf("expected an offline warning, got %v", warnings)
	}
	if got := readCopy(t, s); got != "stale local" {
		t.Fatalf("offline read clobbered the copy: %q", got)
	}
}

// --- Offline read with no copy is an error ---

func TestForReadOfflineNoCopyErrors(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{offline: true}
	s := newSyncer(t, b, &now)
	// No copy, no state → stale by definition, offline → error.

	_, err := s.ForRead(context.Background())
	if err == nil {
		t.Fatal("expected an error: offline with nothing to read")
	}
	if !errors.Is(err, ErrOffline) {
		t.Fatalf("expected ErrOffline, got %v", err)
	}
}

// --- Offline write is lossless: dirty + later push ---

func TestOfflineWriteThenOnlineSync(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote base"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	// Establish a clean fresh base first.
	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	writeCopy(t, s, "important local edit")

	// Go offline before pushing.
	b.mu.Lock()
	b.offline = true
	b.mu.Unlock()

	warnings, err := s.AfterWrite(context.Background(), "finador: add", (&stubMerge{}).fn)
	if err != nil {
		t.Fatalf("offline AfterWrite must not error: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "not pushed") {
		t.Fatalf("expected a 'not pushed' warning, got %v", warnings)
	}
	st, _ := s.loadState()
	if !st.Dirty {
		t.Fatal("expected dirty=true after offline write")
	}
	if got := readCopy(t, s); got != "important local edit" {
		t.Fatalf("offline write lost the edit: %q", got)
	}

	// Back online: a Sync pushes the dirty copy.
	b.mu.Lock()
	b.offline = false
	b.mu.Unlock()

	if _, err = s.Sync(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	b.mu.Lock()
	remote := string(b.data)
	b.mu.Unlock()
	if remote != "important local edit" {
		t.Fatalf("dirty copy not pushed on reconnect: %q", remote)
	}
	st, _ = s.loadState()
	if st.Dirty {
		t.Fatal("expected dirty=false after a successful Sync")
	}
}

// --- DIRTY IS NOT CLOBBERED on read ---

func TestForReadDirtyNotClobbered(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("newer remote"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "unpushed local edit")
	old := now.Add(-2 * time.Hour) // very stale...
	if err := s.saveState(state{SHA: "shaOld", LastPull: old, Dirty: true}); err != nil {
		t.Fatal(err)
	}

	warnings, err := s.ForRead(context.Background())
	if err != nil {
		t.Fatalf("ForRead: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	// ...but dirty must short-circuit: no Fetch, copy intact.
	if b.fetches != 0 {
		t.Fatalf("dirty read must not Fetch, got %d", b.fetches)
	}
	if got := readCopy(t, s); got != "unpushed local edit" {
		t.Fatalf("dirty copy was clobbered: %q", got)
	}
}

// --- DIRTY IS NOT CLOBBERED on write: must go through merge ---

func TestForWriteDirtyRoutesThroughMerge(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	// Remote has advanced since the dirty copy's base, so the reconcile push
	// will conflict and must merge - never overwrite the local edit blindly.
	b := &fakeBackend{data: []byte("remote moved on"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "dirty local edit")
	if err := s.saveState(state{SHA: "shaOld", LastPull: now.Add(-2 * time.Hour), Dirty: true}); err != nil {
		t.Fatal(err)
	}

	m := &stubMerge{}
	warnings, err := s.ForWrite(context.Background(), m.fn)
	if err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if m.calls != 1 {
		t.Fatalf("dirty ForWrite must reconcile via merge, calls=%d", m.calls)
	}
	// The merged content must include the local edit (no clobber).
	got := readCopy(t, s)
	if !strings.Contains(got, "dirty local edit") {
		t.Fatalf("local edit lost during reconcile: %q", got)
	}
	st, _ := s.loadState()
	if st.Dirty {
		t.Fatal("expected dirty=false after reconcile")
	}
	b.mu.Lock()
	remote := string(b.data)
	b.mu.Unlock()
	if !strings.Contains(remote, "dirty local edit") {
		t.Fatalf("reconciled remote missing local edit: %q", remote)
	}
}

// --- Dirty ForWrite offline: stays dirty, proceeds, warns ---

func TestForWriteDirtyOfflineStaysDirty(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{offline: true}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "dirty offline edit")
	if err := s.saveState(state{SHA: "shaOld", LastPull: now.Add(-2 * time.Hour), Dirty: true}); err != nil {
		t.Fatal(err)
	}

	warnings, err := s.ForWrite(context.Background(), (&stubMerge{}).fn)
	if err != nil {
		t.Fatalf("ForWrite offline must not error: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "push later") {
		t.Fatalf("expected a 'push later' warning, got %v", warnings)
	}
	st, _ := s.loadState()
	if !st.Dirty {
		t.Fatal("expected to stay dirty while offline")
	}
	if got := readCopy(t, s); got != "dirty offline edit" {
		t.Fatalf("offline dirty ForWrite clobbered the copy: %q", got)
	}
}

// --- First push: remote missing, copy created by caller, push with base "" ---

func TestFirstPushCreatesRemote(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{} // empty: sha == "" → ErrRemoteMissing
	s := newSyncer(t, b, &now)

	// ForWrite with nothing anywhere: first-init, must proceed without error.
	warnings, err := s.ForWrite(context.Background(), (&stubMerge{}).fn)
	if err != nil {
		t.Fatalf("ForWrite first-init: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings on first init: %v", warnings)
	}
	st, _ := s.loadState()
	if st.SHA != "" {
		t.Fatalf("expected empty sha on first init, got %q", st.SHA)
	}

	// Caller creates the working copy and saves it.
	writeCopy(t, s, "first content")

	if _, err := s.AfterWrite(context.Background(), "finador: init", (&stubMerge{}).fn); err != nil {
		t.Fatalf("AfterWrite first push: %v", err)
	}
	b.mu.Lock()
	remote := string(b.data)
	sha := b.sha
	b.mu.Unlock()
	if remote != "first content" {
		t.Fatalf("first push didn't create the remote content: %q", remote)
	}
	if sha == "" {
		t.Fatal("expected the remote to have a sha after first push")
	}
	st, _ = s.loadState()
	if st.SHA != sha || st.Dirty {
		t.Fatalf("state after first push: sha=%q dirty=%v", st.SHA, st.Dirty)
	}
}

// --- Auth error surfaces (distinct from offline) ---

func TestAfterWriteAuthErrorSurfaces(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{authError: true}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "local")
	if err := s.saveState(state{SHA: "", LastPull: now, Dirty: false}); err != nil {
		t.Fatal(err)
	}

	_, err := s.AfterWrite(context.Background(), "msg", (&stubMerge{}).fn)
	if !errors.Is(err, ErrRemoteAuth) {
		t.Fatalf("expected ErrRemoteAuth, got %v", err)
	}

	// DATA SAFETY: even though the push failed with an error (not offline),
	// the state must be persisted dirty so a later read does not clobber the
	// just-mutated working copy.
	st, _ := s.loadState()
	if !st.Dirty {
		t.Fatal("expected dirty=true persisted after a failed push")
	}
	// A subsequent read (online again) must NOT overwrite the dirty copy.
	b.mu.Lock()
	b.authError = false
	b.data = []byte("remote content")
	b.sha = "shaServer"
	b.mu.Unlock()
	if _, err := s.ForRead(context.Background()); err != nil {
		t.Fatalf("ForRead after failed push: %v", err)
	}
	if got := readCopy(t, s); got != "local" {
		t.Fatalf("dirty copy clobbered by read after a failed push: %q", got)
	}
}

// --- Conflict with a failing merge surfaces the merge error ---

func TestAfterWriteConflictMergeFailureSurfaces(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("base"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("ForWrite: %v", err)
	}
	writeCopy(t, s, "local")
	b.concurrentChange("remote moved")

	if _, err := s.AfterWrite(context.Background(), "msg", failMerge); err == nil {
		t.Fatal("expected a merge failure to surface")
	}
}

// --- Sync with a clean state just refreshes ---

func TestSyncCleanRefreshes(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote fresh"), sha: "shaR", counter: 9}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "old")
	if err := s.saveState(state{SHA: "shaOld", LastPull: now.Add(-2 * time.Hour), Synced: digest([]byte("old"))}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Sync(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if got := readCopy(t, s); got != "remote fresh" {
		t.Fatalf("Sync didn't refresh the copy: %q", got)
	}
	if b.pushes != 0 {
		t.Fatalf("clean Sync should not Push, got %d", b.pushes)
	}
}

func TestForReadOnEmptyRemoteErrs(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{} // empty: Fetch returns ErrRemoteMissing
	s := newSyncer(t, b, &now)
	if _, err := s.ForRead(context.Background()); !errors.Is(err, ErrRemoteMissing) {
		t.Fatalf("ForRead on an empty remote = %v, want ErrRemoteMissing", err)
	}
}

func TestAdoptSeedsEmptyRemote(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{}
	s := newSyncer(t, b, &now)

	if err := s.Adopt(context.Background(), []byte("ENCRYPTED"), "adopt", false); err != nil {
		t.Fatal(err)
	}
	// pushed to the backend and installed as the working copy
	if got := readCopy(t, s); got != "ENCRYPTED" {
		t.Fatalf("working copy = %q, want ENCRYPTED", got)
	}
	data, _, err := b.Fetch(context.Background())
	if err != nil || string(data) != "ENCRYPTED" {
		t.Fatalf("remote = %q (err %v), want ENCRYPTED", data, err)
	}
	// state reflects a clean, freshly-pulled copy → next read won't re-pull
	if sha, _, dirty := s.Status(); sha == "" || dirty {
		t.Fatalf("state after adopt: sha=%q dirty=%v", sha, dirty)
	}
}

func TestAdoptRefusesExistingUnlessForce(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{}
	s := newSyncer(t, b, &now)
	if _, err := b.Push(context.Background(), []byte("OLD"), "", "seed"); err != nil {
		t.Fatal(err)
	}
	if err := s.Adopt(context.Background(), []byte("NEW"), "adopt", false); err == nil {
		t.Fatal("adopt should refuse to overwrite an existing remote file")
	}
	if err := s.Adopt(context.Background(), []byte("NEW"), "adopt", true); err != nil {
		t.Fatalf("forced adopt: %v", err)
	}
	if data, _, _ := b.Fetch(context.Background()); string(data) != "NEW" {
		t.Fatalf("remote = %q, want NEW after forced adopt", data)
	}
}

// scriptedBackend answers each call from a script, so a test can put the
// remote in a state the in-memory fake cannot reach (a push that conflicts
// forever, a fetch that goes offline mid-conflict).
type scriptedBackend struct {
	fetch  func() ([]byte, Version, error)
	push   func(data []byte, base Version) (Version, error)
	pushes int
}

func (s *scriptedBackend) Describe() string                  { return "scripted:remote" }
func (s *scriptedBackend) CheckAccess(context.Context) error { return nil }

func (s *scriptedBackend) Fetch(context.Context) ([]byte, Version, error) { return s.fetch() }

func (s *scriptedBackend) Push(_ context.Context, data []byte, base Version, _ string) (Version, error) {
	s.pushes++
	return s.push(data, base)
}

// --- Sync on a dirty copy: push first, then refresh ---

func TestSyncDirtyPushesThenRefreshes(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "local edit")
	if err := s.saveState(state{SHA: "sha1", LastPull: now.Add(-2 * time.Hour), Dirty: true}); err != nil {
		t.Fatal(err)
	}

	warnings, err := s.Sync(context.Background(), (&stubMerge{}).fn)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none", warnings)
	}
	b.mu.Lock()
	remote := string(b.data)
	b.mu.Unlock()
	if remote != "local edit" {
		t.Errorf("remote = %q, want the pushed local edit", remote)
	}
	if got := readCopy(t, s); got != "local edit" {
		t.Errorf("copy after the refresh = %q, want the pushed content", got)
	}
	sha, lastPull, dirty := s.Status()
	if dirty || sha == "" || !lastPull.Equal(now) {
		t.Errorf("state after Sync: sha=%q lastPull=%v dirty=%v", sha, lastPull, dirty)
	}
}

// Offline, Sync says so and stops: it must not fall through to the refresh,
// which would pull the remote over the unpushed working copy.
func TestSyncDirtyOfflineKeepsTheCopy(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("remote"), sha: "sha1", counter: 1, offline: true}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "local edit")
	if err := s.saveState(state{SHA: "sha1", Dirty: true}); err != nil {
		t.Fatal(err)
	}
	warnings, err := s.Sync(context.Background(), (&stubMerge{}).fn)
	if err != nil {
		t.Fatalf("Sync offline: %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "offline") {
		t.Errorf("warnings = %v, want one offline warning", warnings)
	}
	if got := readCopy(t, s); got != "local edit" {
		t.Errorf("copy = %q, want the unpushed edit kept", got)
	}
	if _, _, dirty := s.Status(); !dirty {
		t.Error("state must stay dirty while the push is deferred")
	}
	if b.fetches != 0 {
		t.Errorf("fetches = %d, an offline Sync must not try to refresh", b.fetches)
	}
}

// A concurrent write from the other client turns Sync into a merge: the remote
// ends up holding both sides, and so does the working copy.
func TestSyncDirtyConflictMerges(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("base"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)

	writeCopy(t, s, "local edit")
	if err := s.saveState(state{SHA: "sha1", Dirty: true}); err != nil {
		t.Fatal(err)
	}
	b.concurrentChange("android edit")

	merge := &stubMerge{}
	if _, err := s.Sync(context.Background(), merge.fn); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if merge.calls != 1 {
		t.Errorf("merge calls = %d, want 1", merge.calls)
	}
	got := readCopy(t, s)
	for _, want := range []string{"local edit", "android edit", mergeMarker} {
		if !strings.Contains(got, want) {
			t.Errorf("copy = %q, want it to contain %q", got, want)
		}
	}
	if _, _, dirty := s.Status(); dirty {
		t.Error("state should be clean after a successful merge-and-push")
	}
}

// A remote that keeps moving cannot be pushed to forever: the loop is bounded,
// says so, and leaves the working copy dirty for the next attempt.
func TestPushGivesUpAfterBoundedConflicts(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	moving := 0
	b := &scriptedBackend{
		fetch: func() ([]byte, Version, error) {
			moving++
			return []byte(fmt.Sprintf("remote %d", moving)), Version(fmt.Sprintf("sha%d", moving)), nil
		},
		push: func([]byte, Version) (Version, error) { return "", ErrRemoteConflict },
	}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "local")

	merge := &stubMerge{}
	_, err := s.AfterWrite(context.Background(), "msg", merge.fn)
	if !errors.Is(err, ErrRemoteConflict) {
		t.Fatalf("AfterWrite = %v, want a bounded-conflict error wrapping ErrRemoteConflict", err)
	}
	if !strings.Contains(err.Error(), "attempts") {
		t.Errorf("error = %v, want it to name the attempt bound", err)
	}
	if b.pushes != maxPushRetries || merge.calls != maxPushRetries {
		t.Errorf("pushes=%d merges=%d, want %d of each", b.pushes, merge.calls, maxPushRetries)
	}
	if _, _, dirty := s.Status(); !dirty {
		t.Error("the copy must stay dirty after giving up")
	}
}

// Going offline BETWEEN the conflicting push and the reconciling fetch must be
// an error, not a silent "deferred": the merge never happened, so treating it
// as offline-and-clean would lose the remote's side at the next push.
func TestReconcileOfflineMidConflictIsAnError(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &scriptedBackend{
		fetch: func() ([]byte, Version, error) { return nil, "", ErrOffline },
		push:  func([]byte, Version) (Version, error) { return "", ErrRemoteConflict },
	}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "local")

	_, err := s.AfterWrite(context.Background(), "msg", (&stubMerge{}).fn)
	if err == nil || !strings.Contains(err.Error(), "fetch remote for merge") {
		t.Fatalf("AfterWrite = %v, want the mid-conflict fetch failure", err)
	}
	if !errors.Is(err, ErrOffline) {
		t.Errorf("error = %v, want it to wrap ErrOffline", err)
	}
	if got := readCopy(t, s); got != "local" {
		t.Errorf("copy = %q, want the local content preserved", got)
	}
	if _, _, dirty := s.Status(); !dirty {
		t.Error("the copy must stay dirty after a failed reconcile")
	}
}

// A conflict with no merge function is refused rather than resolved by
// overwriting one side.
func TestPushConflictWithoutMergeRefuses(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("base"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "local")
	if err := s.saveState(state{SHA: "stale"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.AfterWrite(context.Background(), "msg", nil)
	if err == nil || !strings.Contains(err.Error(), "no merge function") {
		t.Fatalf("AfterWrite without a merge = %v, want a refusal", err)
	}
}

// --- The state sidecar ---

// A missing sidecar is the normal first-run state: zero values, no error.
func TestStatusWithoutSidecar(t *testing.T) {
	now := time.Now()
	s := newSyncer(t, &fakeBackend{}, &now)
	if s.HasWorkingCopy() {
		t.Error("HasWorkingCopy should be false before anything is written")
	}
	sha, lastPull, dirty := s.Status()
	if sha != "" || !lastPull.IsZero() || dirty {
		t.Errorf("Status = %q/%v/%v, want the zero state", sha, lastPull, dirty)
	}
	if err := s.EnsureDir(); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	info, err := os.Stat(filepath.Dir(s.WorkingCopy()))
	if err != nil {
		t.Fatalf("stat checkout dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("checkout dir mode = %o, want 700", perm)
	}
	writeCopy(t, s, "x")
	if !s.HasWorkingCopy() {
		t.Error("HasWorkingCopy should be true once the copy exists")
	}
	// and it says so when the directory cannot be created at all
	blocked := newSyncer(t, &fakeBackend{}, &now)
	if err := os.WriteFile(filepath.Dir(blocked.WorkingCopy()), []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := blocked.EnsureDir(); err == nil || !strings.Contains(err.Error(), "checkout dir") {
		t.Errorf("EnsureDir over a file = %v, want a checkout-directory error", err)
	}
	if s.Describe() != "fake:remote" {
		t.Errorf("Describe = %q, want the backend's own identifier", s.Describe())
	}
}

// A corrupted sidecar is never guessed at: Status degrades to the zero value,
// but every path that would touch the remote refuses loudly - reading it wrong
// is how an unpushed copy gets clobbered.
func TestCorruptedSidecarIsLoud(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{data: []byte("remote"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "local")
	if err := atomicWrite(s.statePath, []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	if sha, lastPull, dirty := s.Status(); sha != "" || !lastPull.IsZero() || dirty {
		t.Errorf("Status on a corrupted sidecar = %q/%v/%v, want the zero state", sha, lastPull, dirty)
	}
	ctx := context.Background()
	merge := (&stubMerge{}).fn
	for name, err := range map[string]error{
		"ForRead":    firstErr(s.ForRead(ctx)),
		"ForWrite":   firstErr(s.ForWrite(ctx, merge)),
		"AfterWrite": firstErr(s.AfterWrite(ctx, "msg", merge)),
		"Sync":       firstErr(s.Sync(ctx, merge)),
		"Adopt":      s.Adopt(ctx, []byte("x"), "msg", true),
	} {
		if err == nil || !strings.Contains(err.Error(), "parse sync state") {
			t.Errorf("%s = %v, want a parse error", name, err)
		}
	}
	if got := readCopy(t, s); got != "local" {
		t.Errorf("copy = %q, want it untouched while the state is unreadable", got)
	}
}

// firstErr drops the warnings of a (warnings, error) pair.
func firstErr(_ []string, err error) error { return err }

// Adopt is a one-time migration: when the push fails, nothing is installed
// locally either, so a retry starts from the same place.
func TestAdoptPushFailureLeavesNothingBehind(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{offline: true}
	s := newSyncer(t, b, &now)
	if err := s.Adopt(context.Background(), []byte("ENCRYPTED"), "adopt", false); !errors.Is(err, ErrOffline) {
		t.Fatalf("Adopt offline = %v, want ErrOffline", err)
	}
	if s.HasWorkingCopy() {
		t.Error("a failed adopt must not install a working copy")
	}
	if sha, _, _ := s.Status(); sha != "" {
		t.Errorf("sha = %q, want the state untouched", sha)
	}
}

// The working copy and its sidecar live side by side under the checkout
// directory, at a path derived from the remote's coordinates alone - which is
// how the CLI can name it as the --db default without a Backend.
func TestWorkingCopyLayout(t *testing.T) {
	now := time.Now()
	s := newSyncer(t, &fakeBackend{}, &now)
	gh := GitHub{Owner: "alice", Repo: "data", Path: "portfolio.fin", Branch: "main"}
	standalone, err := WorkingCopyPath(gh)
	if err != nil {
		t.Fatalf("WorkingCopyPath: %v", err)
	}
	if standalone != s.WorkingCopy() {
		t.Errorf("WorkingCopyPath = %q, want the syncer's own copy %q", standalone, s.WorkingCopy())
	}
	if filepath.Base(filepath.Dir(standalone)) != "checkout" {
		t.Errorf("copy = %q, want it under a checkout/ directory", standalone)
	}
	if want := strings.TrimSuffix(s.WorkingCopy(), ".fin") + ".state.json"; s.statePath != want {
		t.Errorf("state path = %q, want %q", s.statePath, want)
	}
	// Each branch has its own remote history and may hold a distinct ledger.
	other := GitHub{Owner: "alice", Repo: "data", Path: "portfolio.fin", Branch: "prod"}
	if hashKey(other) == hashKey(gh) {
		t.Error("different branches must have separate working copies")
	}
}

// NewSyncer falls back to the default freshness window when handed a
// meaningless one, instead of pulling on every single read.
func TestNewSyncerDefaultsPullWindow(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", t.TempDir())
	gh := GitHub{Owner: "a", Repo: "b", Path: "c.fin"}
	for _, d := range []time.Duration{0, -time.Minute} {
		s, err := NewSyncer(&fakeBackend{}, gh, d)
		if err != nil {
			t.Fatalf("NewSyncer(%v): %v", d, err)
		}
		if s.readPullAfter != time.Hour {
			t.Errorf("readPullAfter = %v for %v, want 1h", s.readPullAfter, d)
		}
	}
}

// An auth failure is not an outage: it must surface on every path instead of
// degrading to "offline, using the local copy", which would hide a revoked
// token for as long as the working copy answers.
func TestAuthErrorSurfacesOnEveryPath(t *testing.T) {
	ctx := context.Background()
	merge := (&stubMerge{}).fn
	cases := map[string]func(*Syncer) error{
		"ForRead":  func(s *Syncer) error { return firstErr(s.ForRead(ctx)) },
		"ForWrite": func(s *Syncer) error { return firstErr(s.ForWrite(ctx, merge)) },
		"Sync":     func(s *Syncer) error { return firstErr(s.Sync(ctx, merge)) },
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			now := time.Now()
			s := newSyncer(t, &fakeBackend{authError: true}, &now)
			writeCopy(t, s, "local")
			if err := s.saveState(state{SHA: "sha1", Synced: digest([]byte("local"))}); err != nil {
				t.Fatal(err)
			}
			if err := call(s); !errors.Is(err, ErrRemoteAuth) {
				t.Errorf("%s = %v, want ErrRemoteAuth", name, err)
			}
			if got := readCopy(t, s); got != "local" {
				t.Errorf("copy = %q, want it untouched", got)
			}
		})
	}
}

// A checkout directory that cannot be read or written is reported by every
// path: silently skipping the state or the copy is what turns a crash into a
// clobbered working copy.
func TestUnusableCheckoutDirSurfaces(t *testing.T) {
	ctx := context.Background()
	merge := (&stubMerge{}).fn
	calls := map[string]func(*Syncer) error{
		"ForRead":    func(s *Syncer) error { return firstErr(s.ForRead(ctx)) },
		"ForWrite":   func(s *Syncer) error { return firstErr(s.ForWrite(ctx, merge)) },
		"AfterWrite": func(s *Syncer) error { return firstErr(s.AfterWrite(ctx, "msg", merge)) },
		"Sync":       func(s *Syncer) error { return firstErr(s.Sync(ctx, merge)) },
		"Adopt":      func(s *Syncer) error { return s.Adopt(ctx, []byte("x"), "msg", true) },
	}
	// break says how the checkout directory is made unusable, and what the
	// resulting error must name.
	breaks := map[string]struct {
		apply func(*testing.T, *Syncer)
		want  string
	}{
		"a file sits where the directory belongs": {
			apply: func(t *testing.T, s *Syncer) {
				if err := os.WriteFile(filepath.Dir(s.WorkingCopy()), []byte("not a dir"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: "checkout dir", // cannot create or lock the checkout
		},
		"the directory is read-only": {
			apply: func(t *testing.T, s *Syncer) {
				writeCopy(t, s, "local")
				if err := s.saveState(state{SHA: "sha1"}); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Dir(s.WorkingCopy())
				if err := os.Chmod(dir, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			},
			want: "permission denied", // cannot create the sync lock or a temp file
		},
	}
	for how, brk := range breaks {
		for name, call := range calls {
			t.Run(how+"/"+name, func(t *testing.T) {
				now := time.Now()
				s := newSyncer(t, &fakeBackend{data: []byte("remote"), sha: "sha1", counter: 1}, &now)
				brk.apply(t, s)
				if err := call(s); err == nil || !strings.Contains(err.Error(), brk.want) {
					t.Errorf("%s = %v, want an error naming %q", name, err, brk.want)
				}
			})
		}
	}
}

// With no home directory and no override, there is nowhere to put the working
// copy: say so rather than guessing a path and writing the ledger there.
func TestNoHomeDirectoryIsReported(t *testing.T) {
	t.Setenv("FINADOR_CACHE_DIR", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")
	gh := GitHub{Owner: "a", Repo: "b", Path: "c.fin"}
	if _, err := WorkingCopyPath(gh); err == nil {
		t.Error("WorkingCopyPath should fail with no home and no override")
	}
	if _, err := NewSyncer(&fakeBackend{}, gh, time.Hour); err == nil {
		t.Error("NewSyncer should fail when the working copy has no home")
	}
}

// TestSavedButUnpushedCopySurvivesSync: a write saved the working copy, then
// the process died before AfterWrite could mark it dirty. The copy's bytes
// differ from the last synced ones, so the next Sync pushes them instead of
// pulling the older remote over them.
func TestSavedButUnpushedCopySurvivesSync(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("v1"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatal(err)
	}
	writeCopy(t, s, "v2 saved locally") // the save; AfterWrite never ran

	if _, err := s.Sync(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatal(err)
	}
	if got := readCopy(t, s); got != "v2 saved locally" {
		t.Fatalf("the saved write was clobbered by a pull: copy = %q", got)
	}
	if string(b.data) != "v2 saved locally" {
		t.Fatalf("the saved write never reached the remote: %q", b.data)
	}
}

// TestSaveDuringPushStaysDirty: a second save lands while the first one is
// being pushed. The push succeeds with the first bytes, but the copy now holds
// more: it must stay a local change, pushed next time, never pulled over.
func TestSaveDuringPushStaysDirty(t *testing.T) {
	now := time.Date(2026, 6, 13, 12, 0, 0, 0, time.UTC)
	b := &fakeBackend{data: []byte("v1"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	if _, err := s.ForWrite(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatal(err)
	}
	writeCopy(t, s, "v2")
	b.onPush = func() {
		b.onPush = nil
		writeCopy(t, s, "v3 saved during the push")
	}
	if _, err := s.AfterWrite(context.Background(), "msg", (&stubMerge{}).fn); err != nil {
		t.Fatal(err)
	}
	if _, _, dirty := s.Status(); !dirty {
		t.Fatal("a save made during the push reads as synced")
	}

	now = now.Add(2 * time.Hour) // stale: a clean copy would be pulled now
	if _, err := s.Sync(context.Background(), (&stubMerge{}).fn); err != nil {
		t.Fatal(err)
	}
	if got := readCopy(t, s); got != "v3 saved during the push" {
		t.Fatalf("the second save was lost: copy = %q", got)
	}
	if string(b.data) != "v3 saved during the push" {
		t.Fatalf("the second save never reached the remote: %q", b.data)
	}
}

func TestSaveDuringPullSurvives(t *testing.T) {
	now := time.Now()
	b := &scriptedBackend{}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "base")
	if err := s.saveState(state{SHA: "base-sha", Synced: digest([]byte("base"))}); err != nil {
		t.Fatal(err)
	}
	b.fetch = func() ([]byte, Version, error) {
		writeCopy(t, s, "saved while fetching")
		return []byte("new remote"), "remote-sha", nil
	}
	_, _ = s.ForRead(t.Context())
	if got := readCopy(t, s); got != "saved while fetching" {
		t.Fatalf("fetch overwrote a local save: %q", got)
	}
	if sha, _, dirty := s.Status(); !dirty || sha != "base-sha" {
		t.Fatalf("concurrent edit lost its merge base: sha %q, dirty %v", sha, dirty)
	}
}

func TestSyncKeepsSaveDuringItsPush(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{data: []byte("base"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	if _, err := s.ForWrite(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	writeCopy(t, s, "edit")
	b.onPush = func() { writeCopy(t, s, "later edit") }
	_, _ = s.Sync(t.Context(), nil)
	if got := readCopy(t, s); got != "later edit" {
		t.Fatalf("post-push refresh clobbered the second save: %q", got)
	}
	if _, _, dirty := s.Status(); !dirty {
		t.Error("second edit should still need a push")
	}
}

func TestExistingCopyWithoutSyncStateIsReconciled(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{data: []byte("remote"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "local edit")
	if _, err := s.ForRead(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readCopy(t, s); got != "local edit" {
		t.Fatalf("first read clobbered the untracked copy: %q", got)
	}
	if _, err := s.Sync(t.Context(), (&stubMerge{}).fn); err != nil {
		t.Fatal(err)
	}
	if got := string(b.data); got != "local edit|remote"+mergeMarker {
		t.Fatalf("sync failed to reconcile both sides: %q", got)
	}
}

func TestAfterWriteWithoutChangesDoesNotPush(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{data: []byte("base"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	if _, err := s.ForWrite(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AfterWrite(t.Context(), "no change", nil); err != nil {
		t.Fatal(err)
	}
	if b.pushes != 0 {
		t.Fatalf("an unchanged ledger made %d remote pushes", b.pushes)
	}
}

func TestSwitchBranchBeforeFirstAccessPreservesLegacyCopy(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("FINADOR_CACHE_DIR", cache)
	t.Setenv("FINADOR_CONFIG_DIR", t.TempDir())
	original := GitHub{Owner: "alice", Repo: "data", Path: "portfolio.fin"}
	if err := Save(Config{Source: "github", GitHub: &original}); err != nil {
		t.Fatal(err)
	}
	// Pre-upgrade checkout name did not include the branch.
	legacy := filepath.Join(cache, "checkout", digest([]byte("alice/data/portfolio.fin"))[:32]+".fin")
	if err := atomicWrite(legacy, []byte("pending original edit")); err != nil {
		t.Fatal(err)
	}
	other := original
	other.Branch = "experiment"
	if err := Save(Config{Source: "github", GitHub: &other}); err != nil {
		t.Fatal(err)
	}
	b := &fakeBackend{data: []byte("experimental ledger"), sha: "sha1"}
	s, err := NewSyncer(b, other, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ForRead(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.WorkingCopy() == legacy || readCopy(t, s) != "experimental ledger" {
		t.Fatalf("branch uses a different branch's checkout at %s", s.WorkingCopy())
	}
	for _, branch := range []string{"master", ""} {
		original.Branch = branch
		path, err := WorkingCopyPath(original)
		if err != nil || path != legacy {
			t.Fatalf("old branch %q lost its checkout: %q, %v", branch, path, err)
		}
	}
	got, err := os.ReadFile(legacy)
	if err != nil || string(got) != "pending original edit" {
		t.Fatalf("lost pending edit: %q, %v", got, err)
	}
	// A missing working copy can be pulled again at the existing keychain path.
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}
	if path, err := WorkingCopyPath(original); err != nil || path != legacy {
		t.Fatalf("lost bound checkout path after local removal: %q, %v", path, err)
	}
}

func TestAdoptKeepsUnpushedWorkingCopy(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{data: []byte("original"), sha: "sha1", counter: 1}
	s := newSyncer(t, b, &now)
	if _, err := s.ForWrite(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	writeCopy(t, s, "unpublished")
	// --force is permission to replace the REMOTE with the supplied source.
	if err := s.Adopt(t.Context(), []byte("source"), "adopt", true); err == nil {
		t.Fatal("adopt accepted an existing unpublished working copy")
	}
	if readCopy(t, s) != "unpublished" || string(b.data) != "original" {
		t.Fatal("adopt changed the remote or discarded the unpublished local copy")
	}
}

func TestLegacySidecarUsesGitBlobVersionToProtectUnsavedPush(t *testing.T) {
	// git hash-object --stdin of the three bytes "v1\n" (a pre-fingerprint checkout).
	const base = "626799f0f85326a8c1fc522db584e86cdfccd51f"
	for _, test := range []struct {
		content string
		want    string
	}{
		{"v1\n", "new remote"},
		{"local edit", "local edit"},
	} {
		t.Run(test.content, func(t *testing.T) {
			now := time.Now()
			b := &fakeBackend{data: []byte("new remote"), sha: "new-sha"}
			s := newSyncer(t, b, &now)
			writeCopy(t, s, test.content)
			if err := s.saveState(state{SHA: base}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.ForRead(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := readCopy(t, s); got != test.want {
				t.Fatalf("legacy checkout after stale read is %q, want %q", got, test.want)
			}
		})
	}
}

func TestAdoptCanSeedRemoteFromUntrackedWorkingCopy(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{}
	s := newSyncer(t, b, &now)
	writeCopy(t, s, "unpublished")
	if err := s.Adopt(t.Context(), []byte("unpublished"), "adopt", false); err != nil {
		t.Fatal(err)
	}
	if _, _, dirty := s.Status(); dirty || string(b.data) != "unpublished" {
		t.Fatal("adopting the existing bytes should seed the remote and mark the copy synced")
	}
}

func TestDirtyFlagWithoutWorkingCopyRecoversRemote(t *testing.T) {
	now := time.Now()
	b := &fakeBackend{data: []byte("remote"), sha: "sha1"}
	s := newSyncer(t, b, &now)
	if err := s.saveState(state{SHA: "sha1", Dirty: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ForRead(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readCopy(t, s); got != "remote" {
		t.Fatalf("recovered checkout is %q", got)
	}
}
