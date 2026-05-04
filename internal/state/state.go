// Package state persists the agent's view of which version is currently
// installed, which version preceded it, when each check happened, and any
// recent error. Persistence is JSON in a single file, written via temp +
// rename for atomicity. A sidecar SHA-256 file lets the agent detect
// corruption (or tampering) at startup and refuse to act on bad state.
package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// SchemaVersion is bumped on incompatible state-file changes.
const SchemaVersion = 1

// State is the on-disk view of the agent.
type State struct {
	Schema                  int       `json:"schema_version"`
	CurrentVersion          string    `json:"current_version"`
	CurrentPath             string    `json:"current_path"`
	CurrentInstalledAt      time.Time `json:"current_installed_at,omitempty"`
	PreviousVersion         string    `json:"previous_version,omitempty"`
	PreviousPath            string    `json:"previous_path,omitempty"`
	LastCheckAt             time.Time `json:"last_check_at,omitempty"`
	LastSuccessfulCheckAt   time.Time `json:"last_successful_check_at,omitempty"`
	ConsecutiveFailures     int       `json:"consecutive_failures"`
	LastError               string    `json:"last_error,omitempty"`
	InstallInProgress       bool      `json:"install_in_progress"`
	InstallInProgressAt     time.Time `json:"install_in_progress_at,omitempty"`
	InstallInProgressTarget string    `json:"install_in_progress_target,omitempty"`
}

// New returns a fresh state at the current schema version. The agent
// initializes from this when no on-disk state exists.
func New() *State {
	return &State{Schema: SchemaVersion}
}

// Path returns the canonical paths the loader and saver use.
type Path struct {
	State    string // <stateDir>/state.json
	Checksum string // <stateDir>/state.json.sha256
	stageDir string // <stateDir>/.work
}

// Paths derives all state-file paths from the configured state directory.
func Paths(stateDir string) Path {
	return Path{
		State:    filepath.Join(stateDir, "state.json"),
		Checksum: filepath.Join(stateDir, "state.json.sha256"),
		stageDir: filepath.Join(stateDir, ".work"),
	}
}

// ErrCorrupt indicates the state file's recorded checksum does not match
// the file's actual contents. Callers should treat this as a directive to
// reset state and replay from a clean install.
var ErrCorrupt = errors.New("state file checksum mismatch")

// Load reads state from disk. Returns a fresh ``New()`` state if no file
// exists. Returns ``ErrCorrupt`` if the checksum sidecar disagrees.
func Load(stateDir string) (*State, error) {
	p := Paths(stateDir)
	body, err := os.ReadFile(p.State)
	if errors.Is(err, os.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read state: %w", err)
	}

	expected, err := os.ReadFile(p.Checksum)
	if err == nil && len(expected) > 0 {
		actual := sha256.Sum256(body)
		if hex.EncodeToString(actual[:]) != string(stripWhitespace(expected)) {
			return nil, ErrCorrupt
		}
	}

	s := &State{}
	if err := json.Unmarshal(body, s); err != nil {
		return nil, fmt.Errorf("parse state: %w", err)
	}
	if s.Schema != SchemaVersion {
		return nil, fmt.Errorf("state schema %d != supported %d", s.Schema, SchemaVersion)
	}
	return s, nil
}

// Save writes state to disk atomically: temp file → fsync → rename →
// rewrite the checksum sidecar. Both the state and the checksum are in
// the same directory, so the rename is atomic on a single filesystem.
func Save(stateDir string, s *State) error {
	if s == nil {
		return errors.New("nil state")
	}
	if s.Schema == 0 {
		s.Schema = SchemaVersion
	}
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return fmt.Errorf("ensure state dir: %w", err)
	}

	body, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}

	p := Paths(stateDir)
	tmp, err := os.CreateTemp(stateDir, "state.json.*.tmp")
	if err != nil {
		return fmt.Errorf("create temp state: %w", err)
	}
	defer os.Remove(tmp.Name()) // best-effort cleanup if rename below fails

	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("fsync temp state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state: %w", err)
	}
	if err := os.Rename(tmp.Name(), p.State); err != nil {
		return fmt.Errorf("rename state: %w", err)
	}

	sum := sha256.Sum256(body)
	if err := os.WriteFile(p.Checksum, []byte(hex.EncodeToString(sum[:])), 0o640); err != nil {
		return fmt.Errorf("write checksum sidecar: %w", err)
	}
	return nil
}

// MarkCheckResult updates the timestamps and failure counter after one
// poll cycle. Pass ``nil`` for ``err`` on success.
func (s *State) MarkCheckResult(now time.Time, err error) {
	s.LastCheckAt = now
	if err == nil {
		s.LastSuccessfulCheckAt = now
		s.ConsecutiveFailures = 0
		s.LastError = ""
	} else {
		s.ConsecutiveFailures++
		s.LastError = err.Error()
	}
}

// PromoteInstall records that a freshly-staged version has just become
// the current one. The previous current shifts to ``previous``.
func (s *State) PromoteInstall(version, path string, now time.Time) {
	s.PreviousVersion = s.CurrentVersion
	s.PreviousPath = s.CurrentPath
	s.CurrentVersion = version
	s.CurrentPath = path
	s.CurrentInstalledAt = now
	s.InstallInProgress = false
	s.InstallInProgressTarget = ""
	s.InstallInProgressAt = time.Time{}
}

// Rollback swaps current and previous (used when a health check fails or
// the operator runs ``agent rollback``).
func (s *State) Rollback() {
	s.CurrentVersion, s.PreviousVersion = s.PreviousVersion, s.CurrentVersion
	s.CurrentPath, s.PreviousPath = s.PreviousPath, s.CurrentPath
}

// HasInstallable reports whether ``current`` points at a real file the
// agent can run a health check against.
func (s *State) HasInstallable() bool {
	return s.CurrentVersion != "" && s.CurrentPath != ""
}

// stripWhitespace returns a copy of ``b`` with whitespace removed; checksum
// sidecars sometimes pick up trailing newlines from text editors.
func stripWhitespace(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c != ' ' && c != '\n' && c != '\r' && c != '\t' {
			out = append(out, c)
		}
	}
	return out
}
