package install

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Symlink-based atomic-swap tests are skipped on Windows because the runner
// usually doesn't have SeCreateSymbolicLinkPrivilege; the agent's target is
// Linux/arm64 forward-deployed devices anyway.
func skipIfNoSymlinks(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics differ on Windows runners")
	}
}

func newLayout(t *testing.T) Layout {
	t.Helper()
	return Layout{StateDir: t.TempDir()}
}

func TestStageMovesFileToVersionedPath(t *testing.T) {
	l := newLayout(t)
	src := filepath.Join(l.StateDir, "incoming")
	if err := os.WriteFile(src, []byte("payload v1"), 0o640); err != nil {
		t.Fatal(err)
	}

	dest, err := l.Stage(src, "1.0.0")
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if dest != l.PayloadPath("1.0.0") {
		t.Errorf("dest = %q, want %q", dest, l.PayloadPath("1.0.0"))
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read dest: %v", err)
	}
	if string(got) != "payload v1" {
		t.Errorf("dest contents wrong")
	}
	// Source should be gone.
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("src should be removed after Stage")
	}
}

func TestStageRequiresVersion(t *testing.T) {
	l := newLayout(t)
	src := filepath.Join(l.StateDir, "incoming")
	os.WriteFile(src, []byte("x"), 0o640)
	_, err := l.Stage(src, "")
	if err == nil {
		t.Error("expected error for empty version")
	}
}

func TestPromoteCreatesSymlink(t *testing.T) {
	skipIfNoSymlinks(t)
	l := newLayout(t)
	src := filepath.Join(l.StateDir, "in")
	os.WriteFile(src, []byte("v1"), 0o640)
	dest, err := l.Stage(src, "1.0.0")
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}

	if err := l.Promote(dest); err != nil {
		t.Fatalf("Promote: %v", err)
	}

	target, err := os.Readlink(l.CurrentSymlink())
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if target != dest {
		t.Errorf("symlink target = %q, want %q", target, dest)
	}
}

func TestPromoteSwapsAtomically(t *testing.T) {
	skipIfNoSymlinks(t)
	l := newLayout(t)
	for _, v := range []string{"1.0.0", "1.1.0"} {
		src := filepath.Join(l.StateDir, "in-"+v)
		os.WriteFile(src, []byte("v "+v), 0o640)
		_, err := l.Stage(src, v)
		if err != nil {
			t.Fatal(err)
		}
	}

	if err := l.Promote(l.PayloadPath("1.0.0")); err != nil {
		t.Fatal(err)
	}
	if err := l.Promote(l.PayloadPath("1.1.0")); err != nil {
		t.Fatal(err)
	}

	target, _ := os.Readlink(l.CurrentSymlink())
	if target != l.PayloadPath("1.1.0") {
		t.Errorf("after second Promote, symlink points at %q", target)
	}
	// No leftover ``.new`` symlink.
	if _, err := os.Lstat(l.CurrentSymlink() + ".new"); !os.IsNotExist(err) {
		t.Error("leftover .new symlink should not exist after Promote")
	}
}

func TestRollbackRePointsSymlinkToPrevious(t *testing.T) {
	skipIfNoSymlinks(t)
	l := newLayout(t)

	for _, v := range []string{"1.0.0", "1.1.0"} {
		src := filepath.Join(l.StateDir, "in-"+v)
		os.WriteFile(src, []byte("v "+v), 0o640)
		_, _ = l.Stage(src, v)
	}
	_ = l.Promote(l.PayloadPath("1.0.0"))
	_ = l.Promote(l.PayloadPath("1.1.0"))

	if err := l.Rollback(l.PayloadPath("1.0.0")); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	target, _ := os.Readlink(l.CurrentSymlink())
	if target != l.PayloadPath("1.0.0") {
		t.Errorf("after Rollback, symlink points at %q", target)
	}
}

func TestRollbackRequiresExistingPath(t *testing.T) {
	l := newLayout(t)
	if err := l.Rollback(""); err == nil {
		t.Error("Rollback with empty path should fail")
	}
	if err := l.Rollback(filepath.Join(l.StateDir, "no-such")); err == nil {
		t.Error("Rollback with missing path should fail")
	}
}

func TestPruneOlderDeletesUnlistedVersions(t *testing.T) {
	l := newLayout(t)
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		src := filepath.Join(l.StateDir, "in-"+v)
		os.WriteFile(src, []byte("x"), 0o640)
		_, _ = l.Stage(src, v)
	}
	keep := map[string]bool{"1.1.0": true, "1.2.0": true}
	if err := l.PruneOlder(keep); err != nil {
		t.Fatalf("PruneOlder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.StateDir, "payloads", "1.0.0")); !os.IsNotExist(err) {
		t.Error("1.0.0 should have been pruned")
	}
	if _, err := os.Stat(l.PayloadPath("1.1.0")); err != nil {
		t.Error("1.1.0 should be kept")
	}
}
