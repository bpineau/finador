// Package store reads and writes the encrypted portfolio file.
//
// Layout (UTF-8 text, one record per line):
//
//	line 1            clear JSON header: format, Argon2 params, salt, file id
//	lines 2..N+1      base64( nonce ‖ AES-256-GCM(record, AAD) ), AAD chains records
//	last line         base64( nonce ‖ AES-256-GCM(head, AAD) ): record count + final tag
//
// Writes are diff-on-save: unchanged record lines are re-emitted byte-for-byte,
// so a small logical change is a small change on disk (git-friendly). The market
// cache lives in a separate local sidecar (see cache.go), never in this file.
package store

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"finador/internal/domain"
	"finador/internal/filelock"
)

// ErrConcurrent signals another process wrote the file since it was opened.
var ErrConcurrent = errors.New("file modified by another process since it was opened - retry the command")

// File is an open, decrypted portfolio file.
type File struct {
	Path string
	Book *domain.Book

	hdr      header
	hdrLine  []byte // exact on-disk header bytes (so re-emission is byte-stable)
	hdrHash  []byte // sha256(hdrLine), the AAD prefix
	keyLog   [32]byte
	keyCache [32]byte
	entries  []entry
	snap     snapshot
	disk     [sha256.Size]byte // hash of the encrypted file last opened or written; zero at Create
}

// Create makes a new encrypted file holding an empty Book. It refuses to overwrite.
func Create(path, password string) (*File, error) {
	h := defaultHeader()
	hdrLine := h.encode()
	hh := sha256.Sum256(hdrLine)
	keyLog, keyCache := deriveKeys(password, h)
	f := &File{
		Path: path, Book: domain.NewBook(),
		hdr: h, hdrLine: hdrLine, hdrHash: hh[:],
		keyLog: keyLog, keyCache: keyCache,
		snap: snapshotOf(domain.NewBook()),
	}
	if err := f.Save(); err != nil {
		return nil, err
	}
	return f, nil
}

// Open reads and decrypts a file. A wrong password and a tampered file are
// indistinguishable by construction: both yield domain.ErrBadPassword.
func Open(path, password string) (*File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s does not exist - run 'finador init' to create it", path)
		}
		return nil, err
	}
	h, hdrLine, entries, keyLog, keyCache, err := readLog(path, raw, password)
	if err != nil {
		return nil, err
	}
	book, err := replay(entries)
	if err != nil {
		return nil, fmt.Errorf("%s: unreadable content: %w", path, err)
	}
	hh := sha256.Sum256(hdrLine)
	f := &File{
		Path: path, Book: book,
		hdr: h, hdrLine: hdrLine, hdrHash: hh[:],
		keyLog: keyLog, keyCache: keyCache,
		entries: entries, snap: snapshotOf(book),
	}
	f.loadCache()
	f.disk = sha256.Sum256(raw)
	return f, nil
}

// ReloadIfChanged refreshes this open File after a competing writer. The
// on-disk header must still belong to the unlocked ledger. No password is kept.
func (f *File) ReloadIfChanged() error {
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	if digest == f.disk {
		return nil
	}
	lines := logLines(raw)
	if len(lines) < 2 || lines[0] != string(f.hdrLine) {
		return fmt.Errorf("%s: %w", f.Path, domain.ErrBadPassword)
	}
	entries, err := authenticateEntries(f.Path, lines, f.hdrHash, f.keyLog)
	if err != nil {
		return err
	}
	book, err := replay(entries)
	if err != nil {
		return fmt.Errorf("%s: unreadable content: %w", f.Path, err)
	}
	restoreMarket(book, f.Book.Market)
	f.Book = book
	f.entries = entries
	f.snap = snapshotOf(book)
	f.disk = digest
	return nil
}

// checkDisk verifies the exact bytes that this writer built on. Call it under
// the ledger lock so another cooperating writer cannot change them before the
// rename. A new file expects an absent path, an existing file expects its hash.
func (f *File) checkDisk() error {
	raw, err := os.ReadFile(f.Path)
	exists := err == nil
	if !exists && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if f.disk == ([sha256.Size]byte{}) {
		if exists {
			return fmt.Errorf("%s already exists", f.Path)
		}
		return nil
	}
	if !exists || sha256.Sum256(raw) != f.disk {
		return fmt.Errorf("%s: %w", f.Path, ErrConcurrent)
	}
	return nil
}

// Save appends the records needed to materialize the current Book, re-emitting
// unchanged lines byte-for-byte, then writes atomically (tmp + fsync + rename;
// the previous version becomes .bak). Optimistic concurrency: ErrConcurrent if
// another process wrote since Open.
func (f *File) Save() error {
	unlock, err := filelock.Lock(f.Path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()

	if err := f.checkDisk(); err != nil {
		return err
	}
	changes := diff(f.snap, f.Book)
	if len(changes) == 0 && f.disk != ([sha256.Size]byte{}) {
		return nil
	}

	g := gcmOf(f.keyLog)
	entries := append([]entry(nil), f.entries...) // local copy: commit only on success
	prev := lastTagOrZero(entries)
	seq := uint64(len(entries))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, r := range changes {
		seq++
		r.Ts = now // stamp each NEW record at save time (part of the sealed plaintext)
		line, tag := sealLine(g, f.hdrHash, seq, prev, r)
		entries = append(entries, entry{line: line, tag: tag, rec: r})
		prev = tag
	}
	head := sealHead(g, f.hdrHash, len(entries), lastTagOrZero(entries))
	out := writeLog(f.hdrLine, entries, head)

	if err := atomicWrite(f.Path, out, true); err != nil {
		return err
	}
	f.entries = entries
	f.snap = snapshotOf(f.Book)
	f.disk = sha256.Sum256(out)
	return nil
}

// atomicWrite writes data to path via tmp + fsync + rename, then fsyncs the
// parent directory so the rename itself survives a crash. When backup is true,
// the previous version is kept as .bak via a hard link (not a rename: a rename
// would open a window with no file at path at all - a crash there would leave
// only the .bak, which reads as a vanished ledger).
func atomicWrite(path string, data []byte, backup bool) error {
	// Quote-cache writers share a path without taking the ledger lock. Each
	// writer must own its temporary inode until its rename has completed.
	w, err := os.CreateTemp(filepath.Dir(path), ".finador-*.tmp")
	if err != nil {
		return err
	}
	tmp := w.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := w.Write(data); err != nil {
		w.Close()
		return err
	}
	if err := w.Sync(); err != nil {
		w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	if backup {
		if _, err := os.Stat(path); err == nil {
			if err := os.Remove(path + ".bak"); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if err := os.Link(path, path+".bak"); err != nil {
				// Filesystem without hard links: fall back to the rename dance,
				// accepting its brief no-file-at-path window.
				if err := os.Rename(path, path+".bak"); err != nil {
					return err
				}
			}
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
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

// Compact rewrites a minimal log: the latest record of every entity, with its
// original ts, sealed as a fresh chain. Superseded records go; a deleted
// entity keeps its tombstone (one line) and every record keeps its ts, so a
// stale copy merged later can neither resurrect a delete nor win over a newer
// edit just because the compaction looked recent. Unsaved changes are saved
// first. One full-file rewrite; rare.
func (f *File) Compact() error {
	if len(diff(f.snap, f.Book)) > 0 {
		if err := f.Save(); err != nil {
			return err
		}
	}
	latest := map[entityKey]record{}
	var order []entityKey
	for _, e := range f.entries {
		id, err := entityID(e.rec)
		if err != nil {
			return fmt.Errorf("compact: unreadable record id: %w", err)
		}
		k := entityKey{class: classOf(e.rec.K), id: id}
		if _, seen := latest[k]; !seen {
			order = append(order, k)
		}
		latest[k] = e.rec // append order is what replay folds to
	}
	recs := make([]record, 0, len(order))
	for _, k := range order {
		recs = append(recs, latest[k])
	}
	sort.SliceStable(recs, func(i, j int) bool {
		return tsInstant(recs[i].Ts).Before(tsInstant(recs[j].Ts))
	})
	return f.reseal(recs)
}

// Revert drops every unsaved change to the Book: it is rebuilt from the
// records last persisted, keeping the in-memory quote cache. A long-lived
// holder of a File (the web server) calls it when a mutation fails halfway or
// its Save fails, or the next successful Save of an unrelated change would
// persist what was reported as failed.
func (f *File) Revert() error {
	book, err := replay(f.entries)
	if err != nil {
		return fmt.Errorf("%s: unreadable content: %w", f.Path, err)
	}
	restoreMarket(book, f.Book.Market)
	f.Book = book
	f.snap = snapshotOf(book)
	return nil
}
