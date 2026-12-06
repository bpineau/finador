package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"finador/internal/filelock"
)

// state is the sidecar that tracks what the local working copy knows about the
// remote. It lives next to the working copy under the checkout directory.
type state struct {
	SHA      Version   `json:"sha"`      // last-known remote blob sha; "" means "remote has no file yet"
	LastPull time.Time `json:"lastPull"` // when the working copy was last refreshed from the remote
	Dirty    bool      `json:"dirty"`    // working copy has local changes not yet on the remote

	// Synced is the sha256 of the working-copy bytes known to match the remote
	// at SHA (set by a pull, a push, an adoption). A copy whose bytes differ
	// holds local changes even when Dirty says otherwise: a save that crashed
	// before pushing, or one that landed while a push was in flight. Older
	// sidecars use the Git blob version to establish the same baseline.
	Synced string `json:"synced,omitempty"`
}

// digest is the Synced fingerprint of some working-copy bytes.
func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// localChanges reports whether the working copy holds anything the remote
// lacks: the Dirty flag, or bytes that differ from the last synced ones. A
// pull must never run while it is true, or it would clobber them.
func (s *Syncer) localChanges(st state) bool {
	current, err := s.copyDigest()
	return err != nil || st.unpublished(current)
}

func (st state) unpublished(current string) bool {
	return current != "" && (st.Dirty || current != st.Synced)
}

// copyDigest returns an empty fingerprint only for an absent working copy.
func (s *Syncer) copyDigest() (string, error) {
	data, err := os.ReadFile(s.copyPath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return digest(data), nil
}

// MergeFunc reconciles the remote file (at remotePath) INTO the local working
// copy (at localPath), writing the merged result back to localPath. The CLI will
// implement this with store.Merge; tests pass a stub.
type MergeFunc func(localPath, remotePath string) error

// maxPushRetries bounds the conflict-resolution loop on Push.
const maxPushRetries = 3

// Syncer keeps a local working copy of the remote .fin in sync with a Backend.
// It never decrypts: conflict reconciliation is delegated to a MergeFunc. The
// working copy is what commands open and mutate; this layer pulls it fresh
// before reads/writes and pushes it after writes.
type Syncer struct {
	backend       Backend
	gh            GitHub
	copyPath      string // the .fin working copy commands open
	statePath     string // the JSON state sidecar
	readPullAfter time.Duration
	clock         func() time.Time
}

// NewSyncer builds a Syncer for the given backend and remote coordinates. The
// working copy and state paths are derived from a stable hash of the
// owner/repo/path/branch under the checkout directory.
func NewSyncer(b Backend, gh GitHub, readPullAfter time.Duration) (*Syncer, error) {
	copyPath, err := WorkingCopyPath(gh)
	if err != nil {
		return nil, err
	}
	if readPullAfter <= 0 {
		readPullAfter = time.Hour
	}
	return &Syncer{
		backend:       b,
		gh:            gh,
		copyPath:      copyPath,
		statePath:     strings.TrimSuffix(copyPath, ".fin") + ".state.json",
		readPullAfter: readPullAfter,
		clock:         time.Now,
	}, nil
}

// WorkingCopy returns the path commands open, mutate and save.
func (s *Syncer) WorkingCopy() string { return s.copyPath }

// HasWorkingCopy reports whether a local working copy exists on disk.
func (s *Syncer) HasWorkingCopy() bool { return s.copyExists() }

// Adopt seeds the remote from bytes you already have locally - a one-time
// migration into GitHub mode. It pushes them as the file (no decryption) and
// installs them as the working copy + state, so the next read uses them. It
// refuses to overwrite an existing remote file unless force is set.
func (s *Syncer) Adopt(ctx context.Context, data []byte, message string, force bool) error {
	st, unlock, err := s.lockState()
	if err != nil {
		return err
	}
	defer unlock()
	// Adoption replaces the local checkout as well as the remote. Hold the
	// ledger lock until both are installed so a local save cannot disappear.
	unlockCopy, err := filelock.Lock(s.copyPath + ".lock")
	if err != nil {
		return err
	}
	defer unlockCopy()
	current, err := s.copyDigest()
	if err != nil {
		return err
	}
	adopted := digest(data)
	if current != adopted && st.unpublished(current) {
		return fmt.Errorf("working copy has unpublished changes - run finador sync before adopting")
	}
	var base Version
	switch _, v, ferr := s.backend.Fetch(ctx); {
	case ferr == nil:
		if !force {
			return fmt.Errorf("the remote already holds a file - refusing to overwrite; pass --force, or use `finador sync` to reconcile")
		}
		base = v
	case errors.Is(ferr, ErrRemoteMissing):
		base = ""
	default:
		return ferr
	}
	newSHA, err := s.backend.Push(ctx, data, base, message)
	if err != nil {
		return err
	}
	if err := atomicWrite(s.copyPath, data); err != nil {
		return err
	}
	st.SHA = newSHA
	st.LastPull = s.now()
	st.Dirty = false
	st.Synced = adopted
	return s.saveState(st)
}

// Describe returns the backend's human-readable remote identifier.
func (s *Syncer) Describe() string { return s.backend.Describe() }

// EnsureDir creates the checkout directory (0700) so store.Create/Open can write
// the working copy and its lock sidecar. Pulls go through atomicWrite, which
// already does this, but a first `init` creates the file directly.
func (s *Syncer) EnsureDir() error {
	if err := os.MkdirAll(s.checkoutDir(), 0o700); err != nil {
		return fmt.Errorf("mkdir checkout dir: %w", err)
	}
	return nil
}

// Status returns the current sync state for `finador remote show`: the
// last-known remote blob sha, when the working copy was last pulled, and whether
// it holds unpushed local changes. A missing state sidecar yields the zero value.
func (s *Syncer) Status() (sha string, lastPull time.Time, dirty bool) {
	st, err := s.loadState()
	if err != nil {
		return "", time.Time{}, false
	}
	return string(st.SHA), st.LastPull, s.localChanges(st)
}

// now returns the current time via the (overridable) clock, always set in NewSyncer.
func (s *Syncer) now() time.Time { return s.clock() }

// checkoutDir is the directory holding the working copy and state.
func (s *Syncer) checkoutDir() string { return filepath.Dir(s.copyPath) }

// copyExists reports whether the working copy is present on disk.
func (s *Syncer) copyExists() bool {
	_, err := os.Stat(s.copyPath)
	return err == nil
}

// lockState serializes each remote operation across processes. Local Save only
// needs the ledger lock, which pull takes briefly when installing fetched bytes.
func (s *Syncer) lockState() (state, func(), error) {
	if err := s.EnsureDir(); err != nil {
		return state{}, nil, err
	}
	unlock, err := filelock.Lock(s.statePath + ".lock")
	if err != nil {
		return state{}, nil, fmt.Errorf("lock sync state: %w", err)
	}
	st, err := s.loadState()
	if err != nil {
		unlock()
		return state{}, nil, err
	}
	return st, unlock, nil
}

// loadState reads the state sidecar. A missing sidecar yields the zero value
// (SHA:"", Dirty:false, LastPull: zero) and no error.
func (s *Syncer) loadState() (state, error) {
	data, err := os.ReadFile(s.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return state{}, nil
	}
	if err != nil {
		return state{}, fmt.Errorf("read sync state: %w", err)
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return state{}, fmt.Errorf("parse sync state: %w", err)
	}
	if st.Synced == "" && st.SHA != "" && !st.Dirty {
		// Upgrade the fingerprint only when these bytes actually match the
		// last GitHub blob. A crash before pushing an edit also predates Synced.
		raw, err := os.ReadFile(s.copyPath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return state{}, err
		}
		if err == nil && gitBlobVersion(raw) == st.SHA {
			st.Synced = digest(raw)
		}
	}
	return st, nil
}

// saveState writes the state sidecar atomically (0600), creating the checkout
// directory (0700) if needed.
func (s *Syncer) saveState(st state) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal sync state: %w", err)
	}
	data = append(data, '\n')
	return atomicWrite(s.statePath, data)
}

// atomicWrite writes data to path via a temp file + rename, mode 0600, after
// ensuring the parent directory exists (0700).
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("mkdir checkout dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".finsync.*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		_ = os.Remove(tmpName) // no-op if the rename succeeded
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	syncDir(path)
	return nil
}

// syncDir fsyncs the directory holding path, making a just-renamed entry
// durable. Best-effort: some filesystems refuse to fsync a directory, and the
// data itself was already synced.
func syncDir(path string) {
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return
	}
	defer d.Close()
	_ = d.Sync()
}

// pull refreshes the working copy from the remote. INVARIANT: only call this
// when the working copy is clean (!Dirty) - it overwrites the copy bytes.
//
//   - success           → write remote bytes to the copy, SHA=new,
//     LastPull=now, Dirty=false.
//   - ErrRemoteMissing  → SHA="" (remote has no file yet), copy left as-is.
//   - ErrOffline        → no change; offline=true so the caller can warn.
//   - other errors      → returned.
func (s *Syncer) pull(ctx context.Context, st *state) (offline bool, err error) {
	data, v, err := s.backend.Fetch(ctx)
	switch {
	case err == nil:
		unlock, lerr := filelock.Lock(s.copyPath + ".lock")
		if lerr != nil {
			return false, lerr
		}
		defer unlock()
		current, rerr := s.copyDigest()
		if rerr != nil {
			return false, rerr
		}
		if current != "" && current != st.Synced {
			return false, errors.New("working copy changed during sync - retry to reconcile")
		}
		synced := digest(data)
		if current != synced {
			if werr := atomicWrite(s.copyPath, data); werr != nil {
				return false, werr
			}
		}
		st.SHA = v
		st.LastPull = s.now()
		st.Dirty = false
		st.Synced = synced
		return false, nil
	case errors.Is(err, ErrRemoteMissing):
		st.SHA = ""
		// Leave the working copy as-is; the remote is created on first push.
		return false, nil
	case errors.Is(err, ErrOffline):
		return true, nil
	default:
		return false, err
	}
}

// pushCopy uploads the current working-copy bytes, reconciling conflicts via
// merge and retrying (bounded). It is the only writer of remote state on the
// push side.
//
//   - success          → SHA=new, Dirty=false.
//   - ErrRemoteConflict → Fetch remote into a temp file, merge(copy, temp)
//     (which rewrites the copy = merged), re-Push with the new remote SHA.
//     Bounded retry; SHA/Dirty persisted on eventual success.
//   - ErrOffline       → Dirty=true, offline warning, NO error (local write stands).
//   - ErrRemoteAuth / other → returned.
func (s *Syncer) pushCopy(ctx context.Context, st *state, message string, merge MergeFunc) (offline bool, err error) {
	// DATA SAFETY: the working copy holds unpushed local content for the whole
	// duration of this call. Mark it dirty up front AND persist that to disk
	// before the network push: the push can take seconds, and a crash mid-push
	// must not leave Dirty=false on disk (a later read would then pull and
	// clobber the unpushed copy). Callers persist *st again on return, so the
	// flag is also cleared on success.
	st.Dirty = true
	if serr := s.saveState(*st); serr != nil {
		return false, serr
	}

	base := st.SHA
	for attempt := 0; attempt < maxPushRetries; attempt++ {
		data, rerr := os.ReadFile(s.copyPath)
		if rerr != nil {
			return false, fmt.Errorf("read working copy: %w", rerr)
		}

		newSHA, perr := s.backend.Push(ctx, data, base, message)
		switch {
		case perr == nil:
			st.SHA = newSHA
			st.Dirty = false
			// Synced names the bytes just pushed, not the copy: a save that
			// landed during the request differs from them and stays a local
			// change for the next access to push.
			st.Synced = digest(data)
			st.LastPull = s.now()
			return false, nil

		case errors.Is(perr, ErrOffline):
			// Stays dirty (set above); local write stands, push deferred.
			return true, nil

		case errors.Is(perr, ErrRemoteConflict):
			newBase, merr := s.reconcile(ctx, merge)
			if merr != nil {
				// Stays dirty; the merged-or-original copy is preserved.
				return false, merr
			}
			base = newBase
			// loop and re-push the merged working copy with the fresh base.

		default:
			// ErrRemoteAuth and any other error: stays dirty.
			return false, perr
		}
	}
	return false, fmt.Errorf("push: still conflicting after %d attempts: %w", maxPushRetries, ErrRemoteConflict)
}

// reconcile fetches the current remote into a temp file and merges it into the
// working copy, returning the fresh remote SHA to use as the next push base.
func (s *Syncer) reconcile(ctx context.Context, merge MergeFunc) (Version, error) {
	if merge == nil {
		return "", errors.New("push conflict but no merge function provided")
	}
	remoteData, remoteSHA, ferr := s.backend.Fetch(ctx)
	if ferr != nil {
		// Offline mid-conflict, auth, missing, etc. - surface it; the caller's
		// pushCopy turns ErrOffline into dirty only on the Push path, so here we
		// translate offline into a conflict-time error to avoid a silent loss.
		return "", fmt.Errorf("fetch remote for merge: %w", ferr)
	}

	tmp, err := os.CreateTemp(s.checkoutDir(), ".finmerge.*.tmp")
	if err != nil {
		return "", fmt.Errorf("create merge temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", fmt.Errorf("chmod merge temp: %w", err)
	}
	if _, err := tmp.Write(remoteData); err != nil {
		tmp.Close()
		return "", fmt.Errorf("write merge temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close merge temp: %w", err)
	}

	// merge rewrites the working copy in place with the reconciled content.
	if err := merge(s.copyPath, tmpName); err != nil {
		return "", fmt.Errorf("merge: %w", err)
	}
	return remoteSHA, nil
}

// ForRead makes the working copy reasonably fresh and returns any warnings.
//
//   - Dirty       → use the copy as-is (do NOT clobber unpushed edits); no pull.
//   - else online and stale (now-LastPull > readPullAfter) or no copy yet → pull.
//   - offline     → warn "using local copy"; with no copy at all → error.
//   - otherwise   → use the copy.
func (s *Syncer) ForRead(ctx context.Context) (warnings []string, err error) {
	st, unlock, err := s.lockState()
	if err != nil {
		return nil, err
	}
	defer unlock()

	// INVARIANT 4 / dirty-not-clobbered: never pull over unpushed local edits.
	if s.localChanges(st) {
		return nil, nil
	}

	stale := s.now().Sub(st.LastPull) > s.readPullAfter
	if !stale && s.copyExists() {
		return nil, nil
	}

	offline, perr := s.pull(ctx, &st)
	if perr != nil {
		return nil, perr
	}
	if serr := s.saveState(st); serr != nil {
		return nil, serr
	}
	if offline {
		if !s.copyExists() {
			return nil, fmt.Errorf("%w: no local copy to read", ErrOffline)
		}
		return []string{"offline: using local copy"}, nil
	}
	// Online pull succeeded but the remote has no file yet (ErrRemoteMissing
	// left the copy absent): there is nothing to read - the caller must
	// init or adopt. Surfacing it here beats a cryptic "file does not exist".
	if !s.copyExists() {
		return nil, ErrRemoteMissing
	}
	return nil, nil
}

// ForWrite makes the working copy fresh enough to mutate safely, reconciling
// any dirty state first. After it returns, the caller opens, mutates and saves
// the working copy, then calls AfterWrite.
//
//   - Dirty → reconcile first via pushCopy (merges on conflict). Offline →
//     leave dirty, proceed to mutate on the current copy (warn).
//   - else  → pull (best-effort; offline → warn, proceed on current copy).
//     First-init (ErrRemoteMissing and no copy) → proceed; the caller/store
//     creates the copy and the first push creates the remote.
func (s *Syncer) ForWrite(ctx context.Context, merge MergeFunc) (warnings []string, err error) {
	st, unlock, err := s.lockState()
	if err != nil {
		return nil, err
	}
	defer unlock()

	if s.localChanges(st) {
		// Push the unpushed edits before mutating again so we build on the
		// freshest reconciled base. pushCopy merges on conflict; offline keeps
		// the copy dirty and lets us proceed.
		offline, perr := s.pushCopy(ctx, &st, "finador: sync before write", merge)
		// Persist state regardless: pushCopy keeps Dirty=true on any failure so
		// a later read won't clobber the unpushed working copy.
		if serr := s.saveState(st); serr != nil {
			return nil, serr
		}
		if perr != nil {
			return nil, perr
		}
		if offline {
			warnings = append(warnings, "offline: working copy kept, will push later")
		}
		return warnings, nil
	}

	// Clean copy: pull a fresh base (best-effort).
	offline, perr := s.pull(ctx, &st)
	if perr != nil {
		return nil, perr
	}
	if serr := s.saveState(st); serr != nil {
		return nil, serr
	}
	if offline {
		warnings = append(warnings, "offline: using local copy")
	}
	return warnings, nil
}

// AfterWrite pushes the just-mutated working copy, resolving conflicts via
// merge. Offline → the working copy is kept dirty and pushed at the next online
// access; no error is returned (the local write stands).
func (s *Syncer) AfterWrite(ctx context.Context, message string, merge MergeFunc) (warnings []string, err error) {
	st, unlock, err := s.lockState()
	if err != nil {
		return nil, err
	}
	defer unlock()

	if st.Synced != "" && !s.localChanges(st) && s.copyExists() {
		return nil, nil
	}

	offline, perr := s.pushCopy(ctx, &st, message, merge)
	// Persist state regardless: pushCopy keeps Dirty=true on any failure so a
	// later read won't clobber the just-mutated working copy.
	if serr := s.saveState(st); serr != nil {
		return nil, serr
	}
	if perr != nil {
		return nil, perr
	}
	if offline {
		warnings = append(warnings, "offline: change saved locally, not pushed (will push later)")
	}
	return warnings, nil
}

// Sync forces a reconcile: push if dirty, then refresh. Backs `finador sync`.
func (s *Syncer) Sync(ctx context.Context, merge MergeFunc) (warnings []string, err error) {
	st, unlock, err := s.lockState()
	if err != nil {
		return nil, err
	}
	defer unlock()

	if s.localChanges(st) {
		offline, perr := s.pushCopy(ctx, &st, "finador: sync", merge)
		// Persist state regardless: Dirty stays true on failure, protecting the
		// unpushed working copy from a clobbering refresh below or on next read.
		if serr := s.saveState(st); serr != nil {
			return nil, serr
		}
		if perr != nil {
			return nil, perr
		}
		if offline {
			warnings = append(warnings, "offline: changes kept locally, not pushed")
			return warnings, nil
		}
	}

	// Now clean (or never dirty): refresh from the remote.
	offline, perr := s.pull(ctx, &st)
	if perr != nil {
		return nil, perr
	}
	if serr := s.saveState(st); serr != nil {
		return nil, serr
	}
	if offline {
		warnings = append(warnings, "offline: using local copy")
	}
	return warnings, nil
}
