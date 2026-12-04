package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"finador/internal/filelock"
	"finador/internal/paths"
)

func branchName(gh GitHub) string {
	if gh.Branch == "" {
		return "master"
	}
	return gh.Branch
}

func checkoutKey(coordinates string) string {
	sum := sha256.Sum256([]byte(coordinates))
	return hex.EncodeToString(sum[:16])
}

func hashKey(gh GitHub) string {
	return checkoutKey(gh.Owner + "/" + gh.Repo + "/" + gh.Path + "\x00" + branchName(gh))
}

// WorkingCopyPath returns the checkout for the configured file and branch.
// Pre-branch checkouts stay at their existing paths (also their keychain keys).
func WorkingCopyPath(gh GitHub) (string, error) {
	base, err := paths.Cache()
	if err != nil {
		return "", fmt.Errorf("cache dir: %w", err)
	}
	dir := filepath.Join(base, "checkout")
	scoped := filepath.Join(dir, hashKey(gh)+".fin")
	legacy := filepath.Join(dir, checkoutKey(gh.Owner+"/"+gh.Repo+"/"+gh.Path)+".fin")
	branch, err := legacyBranch(gh, legacy)
	if err != nil {
		return "", err
	}
	if branch == branchName(gh) {
		return legacy, nil
	}
	return scoped, nil
}

// legacyBranch binds an unlabelled checkout once, using the active
// configuration. Save calls it before replacing that config on a branch switch.
func legacyBranch(gh GitHub, legacy string) (string, error) {
	marker := legacy + ".branch"
	branch, err := os.ReadFile(marker)
	if !errors.Is(err, os.ErrNotExist) {
		return string(branch), err
	}
	if _, err := os.Stat(legacy); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	unlock, err := filelock.Lock(legacy + ".lock")
	if err != nil {
		return "", err
	}
	defer unlock()
	branch, err = os.ReadFile(marker)
	if !errors.Is(err, os.ErrNotExist) {
		return string(branch), err
	}
	cfg, err := Load()
	if err != nil {
		return "", err
	}
	old := cfg.GitHub
	if cfg.Source != "github" || old == nil || old.Owner != gh.Owner || old.Repo != gh.Repo || old.Path != gh.Path {
		return "", fmt.Errorf("cannot identify the branch of legacy checkout %s: move it aside and reconcile it with its original branch", legacy)
	}
	name := branchName(*old)
	return name, atomicWrite(marker, []byte(name))
}
