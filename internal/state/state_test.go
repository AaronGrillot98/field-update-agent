package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadReturnsFreshStateWhenFileMissing(t *testing.T) {
	dir := t.TempDir()
	s, err := Load(dir)
	if err != nil {
		t.Fatalf("expected no error for missing state, got %v", err)
	}
	if s.Schema != SchemaVersion {
		t.Errorf("Schema = %d, want %d", s.Schema, SchemaVersion)
	}
	if s.CurrentVersion != "" {
		t.Errorf("expected empty CurrentVersion, got %q", s.CurrentVersion)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)

	original := &State{
		Schema:                SchemaVersion,
		CurrentVersion:        "1.2.3",
		CurrentPath:           "/var/lib/x/payloads/1.2.3/payload",
		CurrentInstalledAt:    now,
		PreviousVersion:       "1.2.2",
		PreviousPath:          "/var/lib/x/payloads/1.2.2/payload",
		LastCheckAt:           now,
		LastSuccessfulCheckAt: now,
		ConsecutiveFailures:   0,
	}

	if err := Save(dir, original); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.CurrentVersion != original.CurrentVersion {
		t.Errorf("CurrentVersion = %q, want %q", loaded.CurrentVersion, original.CurrentVersion)
	}
	if loaded.PreviousVersion != original.PreviousVersion {
		t.Errorf("PreviousVersion = %q, want %q", loaded.PreviousVersion, original.PreviousVersion)
	}
	if !loaded.CurrentInstalledAt.Equal(original.CurrentInstalledAt) {
		t.Errorf("CurrentInstalledAt = %v, want %v", loaded.CurrentInstalledAt, original.CurrentInstalledAt)
	}
}

func TestLoadDetectsCorruption(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, &State{Schema: SchemaVersion, CurrentVersion: "1.0.0"}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Tamper with the state file without updating the sidecar.
	p := Paths(dir)
	tampered := []byte(`{"schema_version":1,"current_version":"99.0.0"}`)
	if err := os.WriteFile(p.State, tampered, 0o640); err != nil {
		t.Fatalf("tamper: %v", err)
	}

	_, err := Load(dir)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("expected ErrCorrupt, got %v", err)
	}
}

func TestSaveIsAtomicViaTempThenRename(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, &State{Schema: SchemaVersion, CurrentVersion: "1.0.0"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// After Save, no leftover *.tmp files should remain in the state dir.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Errorf("found leftover temp file %q", e.Name())
		}
	}
}

func TestMarkCheckResultClearsErrorOnSuccess(t *testing.T) {
	s := New()
	s.LastError = "previous failure"
	s.ConsecutiveFailures = 3

	s.MarkCheckResult(time.Now(), nil)

	if s.LastError != "" {
		t.Errorf("LastError = %q, want empty", s.LastError)
	}
	if s.ConsecutiveFailures != 0 {
		t.Errorf("ConsecutiveFailures = %d, want 0", s.ConsecutiveFailures)
	}
}

func TestMarkCheckResultIncrementsOnFailure(t *testing.T) {
	s := New()
	s.MarkCheckResult(time.Now(), errors.New("boom"))
	s.MarkCheckResult(time.Now(), errors.New("again"))

	if s.ConsecutiveFailures != 2 {
		t.Errorf("ConsecutiveFailures = %d, want 2", s.ConsecutiveFailures)
	}
	if s.LastError != "again" {
		t.Errorf("LastError = %q, want %q", s.LastError, "again")
	}
}

func TestPromoteInstallShiftsCurrentToPrevious(t *testing.T) {
	s := New()
	s.CurrentVersion = "1.0.0"
	s.CurrentPath = "/old/path"

	now := time.Now()
	s.PromoteInstall("1.1.0", "/new/path", now)

	if s.CurrentVersion != "1.1.0" {
		t.Errorf("CurrentVersion = %q, want 1.1.0", s.CurrentVersion)
	}
	if s.PreviousVersion != "1.0.0" {
		t.Errorf("PreviousVersion = %q, want 1.0.0", s.PreviousVersion)
	}
	if s.PreviousPath != "/old/path" {
		t.Errorf("PreviousPath = %q, want /old/path", s.PreviousPath)
	}
	if s.InstallInProgress {
		t.Error("InstallInProgress should be cleared after PromoteInstall")
	}
}

func TestRollbackSwapsVersions(t *testing.T) {
	s := &State{
		CurrentVersion:  "1.1.0",
		CurrentPath:     "/new",
		PreviousVersion: "1.0.0",
		PreviousPath:    "/old",
	}
	s.Rollback()

	if s.CurrentVersion != "1.0.0" {
		t.Errorf("CurrentVersion = %q, want 1.0.0", s.CurrentVersion)
	}
	if s.PreviousVersion != "1.1.0" {
		t.Errorf("PreviousVersion = %q, want 1.1.0", s.PreviousVersion)
	}
}

func TestHasInstallable(t *testing.T) {
	s := New()
	if s.HasInstallable() {
		t.Error("fresh state should not be installable")
	}
	s.CurrentVersion = "1.0.0"
	s.CurrentPath = "/x"
	if !s.HasInstallable() {
		t.Error("populated state should be installable")
	}
}

func TestLoadRejectsFutureSchema(t *testing.T) {
	dir := t.TempDir()
	// Hand-write a state file with a higher schema number to simulate a
	// downgrade scenario. The agent must refuse rather than guess.
	body := []byte(`{"schema_version":99,"current_version":"x"}`)
	p := Paths(dir)
	if err := os.WriteFile(p.State, body, 0o640); err != nil {
		t.Fatalf("write state: %v", err)
	}
	// Don't write a checksum — Load should still parse but reject schema.
	_, err := Load(dir)
	if err == nil {
		t.Fatal("expected error for future schema, got nil")
	}
}
