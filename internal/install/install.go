// Package install lays out where each version of the payload lives on
// disk and performs the atomic swap that makes a freshly-staged version
// the live one.
//
// Layout under stateDir:
//
//	state.json                  — durable agent state
//	payloads/<version>/payload  — the actual file for each version
//	current  -> payloads/<version>/payload  (symlink, atomically swapped)
//
// The "current" symlink is what callers should actually read or execute.
// Atomic swap is via tmp-symlink + rename.
package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Layout knows where files belong relative to a state directory.
type Layout struct {
	StateDir string
}

// PayloadPath is the on-disk path for a specific version.
func (l Layout) PayloadPath(version string) string {
	return filepath.Join(l.StateDir, "payloads", version, "payload")
}

// CurrentSymlink is the symlink that always points at the current
// version's payload (or doesn't exist before the first install).
func (l Layout) CurrentSymlink() string {
	return filepath.Join(l.StateDir, "current")
}

// Stage moves a freshly-downloaded file into its versioned location.
// The source file is consumed (renamed); the caller must not use it again.
func (l Layout) Stage(stagedPath, version string) (string, error) {
	if version == "" {
		return "", errors.New("version is required")
	}
	dest := l.PayloadPath(version)
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return "", fmt.Errorf("create version dir: %w", err)
	}
	// If we already have something at the target (e.g. a previous failed
	// install of the same version), replace it.
	_ = os.Remove(dest)
	if err := moveFile(stagedPath, dest); err != nil {
		return "", fmt.Errorf("stage to versioned path: %w", err)
	}
	return dest, nil
}

// Promote points the ``current`` symlink at ``payloadPath``. Atomic via
// tmp-symlink + rename. After this call, anything reading the symlink
// sees the new payload.
func (l Layout) Promote(payloadPath string) error {
	link := l.CurrentSymlink()
	tmp := link + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(payloadPath, tmp); err != nil {
		return fmt.Errorf("create temp symlink: %w", err)
	}
	if err := os.Rename(tmp, link); err != nil {
		return fmt.Errorf("rename symlink: %w", err)
	}
	return nil
}

// Rollback re-points ``current`` at ``previousPath``. Same atomic
// semantics as Promote.
func (l Layout) Rollback(previousPath string) error {
	if previousPath == "" {
		return errors.New("no previous version to roll back to")
	}
	if _, err := os.Stat(previousPath); err != nil {
		return fmt.Errorf("previous payload missing: %w", err)
	}
	return l.Promote(previousPath)
}

// PruneOlder deletes payloads/<version> for any version not in ``keep``.
// Useful for housekeeping; a future v0.2 caller might bound to N versions.
func (l Layout) PruneOlder(keep map[string]bool) error {
	root := filepath.Join(l.StateDir, "payloads")
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if keep[e.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// moveFile renames if possible (same filesystem) and falls back to copy
// + delete across filesystems. Real deployments will use a single
// filesystem so the rename branch is the common path.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(src)
}
