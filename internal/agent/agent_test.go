package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/AaronGrillot98/field-update-agent/internal/config"
	"github.com/AaronGrillot98/field-update-agent/internal/install"
	"github.com/AaronGrillot98/field-update-agent/internal/manifest"
	"github.com/AaronGrillot98/field-update-agent/internal/state"
	"github.com/AaronGrillot98/field-update-agent/internal/verify"
)

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink semantics require elevation on Windows")
	}
}

type fakeVerifier struct {
	failWith error
	calls    int
}

func (f *fakeVerifier) VerifyArtifact(payloadPath, bundlePath string, p verify.Policy) error {
	f.calls++
	return f.failWith
}

// scenario builds a stub distribution server, a config pointing at it,
// and a fresh agent. shellOK selects a health command that exits 0 on
// the host platform.
type scenario struct {
	srv     *httptest.Server
	cfg     *config.Config
	state   *state.State
	agent   *Agent
	dir     string
	payload []byte
	version string
}

func newScenario(t *testing.T, healthCommand []string, v verify.Verifier) *scenario {
	t.Helper()
	dir := t.TempDir()
	payload := []byte("payload-bytes-v1")
	bundle := []byte(`{"fake":"bundle"}`)
	sum := sha256.Sum256(payload)
	hash := hex.EncodeToString(sum[:])

	mux := http.NewServeMux()
	mux.HandleFunc("/payload", func(w http.ResponseWriter, r *http.Request) { w.Write(payload) })
	mux.HandleFunc("/bundle", func(w http.ResponseWriter, r *http.Request) { w.Write(bundle) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		m := manifest.Manifest{
			Name:              "demo",
			Version:           "1.0.0",
			PayloadURL:        srv.URL + "/payload",
			PayloadSHA256:     hash,
			SigstoreBundleURL: srv.URL + "/bundle",
		}
		_ = json.NewEncoder(w).Encode(m)
	})

	cfg := config.Defaults()
	cfg.ManifestURL = srv.URL + "/manifest.json"
	cfg.StateDir = dir
	cfg.PollInterval = config.Duration(10 * time.Millisecond)
	cfg.HTTPTimeout = config.Duration(5 * time.Second)
	cfg.DownloadTimeout = config.Duration(5 * time.Second)
	cfg.Trust.ExpectedIdentity = "id"
	cfg.Trust.ExpectedIssuer = "iss"
	cfg.HealthCheck.Command = healthCommand
	cfg.HealthCheck.Timeout = config.Duration(2 * time.Second)

	st := state.New()
	a := New(&cfg, st, v, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
	a.Layout = install.Layout{StateDir: dir}

	return &scenario{
		srv:     srv,
		cfg:     &cfg,
		state:   st,
		agent:   a,
		dir:     dir,
		payload: payload,
		version: "1.0.0",
	}
}

func TestAgentInstallsNewVersion(t *testing.T) {
	skipOnWindows(t)
	s := newScenario(t, []string{"sh", "-c", "exit 0"}, &fakeVerifier{})

	if err := s.agent.CheckOnce(context.Background()); err != nil {
		t.Fatalf("CheckOnce: %v", err)
	}

	if s.state.CurrentVersion != s.version {
		t.Errorf("CurrentVersion = %q, want %q", s.state.CurrentVersion, s.version)
	}
	target, err := os.Readlink(s.agent.Layout.CurrentSymlink())
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if !strings.Contains(target, "1.0.0") {
		t.Errorf("symlink target %q should contain version", target)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read installed payload: %v", err)
	}
	if string(got) != string(s.payload) {
		t.Error("installed payload bytes differ from served payload")
	}
}

func TestAgentSkipsWhenAlreadyOnLatest(t *testing.T) {
	skipOnWindows(t)
	s := newScenario(t, []string{"sh", "-c", "exit 0"}, &fakeVerifier{})

	if err := s.agent.CheckOnce(context.Background()); err != nil {
		t.Fatalf("first CheckOnce: %v", err)
	}
	v := s.agent.Verifier.(*fakeVerifier)
	callsAfterFirst := v.calls

	if err := s.agent.CheckOnce(context.Background()); err != nil {
		t.Fatalf("second CheckOnce: %v", err)
	}
	if v.calls != callsAfterFirst {
		t.Errorf("verifier should not be called when already on latest; calls = %d", v.calls)
	}
}

func TestAgentRollsBackOnHealthCheckFailure(t *testing.T) {
	skipOnWindows(t)
	s := newScenario(t, []string{"sh", "-c", "exit 0"}, &fakeVerifier{})
	if err := s.agent.CheckOnce(context.Background()); err != nil {
		t.Fatalf("seed install: %v", err)
	}

	// Now bump the manifest to 2.0.0 with a bad payload hash so the
	// download succeeds but a follow-up health check would fail. We
	// instead use a failing health command to test rollback specifically.
	newPayload := []byte("payload-bytes-v2")
	sum := sha256.Sum256(newPayload)
	newHash := hex.EncodeToString(sum[:])

	mux := http.NewServeMux()
	mux.HandleFunc("/payload", func(w http.ResponseWriter, r *http.Request) { w.Write(newPayload) })
	mux.HandleFunc("/bundle", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(manifest.Manifest{
			Name:              "demo",
			Version:           "2.0.0",
			PayloadURL:        s.srv.URL + "/payload2",
			PayloadSHA256:     newHash,
			SigstoreBundleURL: s.srv.URL + "/bundle2",
		})
	})
	mux.HandleFunc("/payload2", func(w http.ResponseWriter, r *http.Request) { w.Write(newPayload) })
	mux.HandleFunc("/bundle2", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	srv2 := httptest.NewServer(mux)
	t.Cleanup(srv2.Close)
	s.cfg.ManifestURL = srv2.URL + "/manifest.json"

	// Switch the health check to fail-mode for the second install.
	s.cfg.HealthCheck.Command = []string{"sh", "-c", "exit 1"}

	err := s.agent.CheckOnce(context.Background())
	if err == nil {
		t.Fatal("expected error from health check failure")
	}

	// Symlink should still point at the original (1.0.0) payload.
	target, _ := os.Readlink(s.agent.Layout.CurrentSymlink())
	if !strings.Contains(target, "1.0.0") {
		t.Errorf("after rollback, symlink should point at 1.0.0; got %q", target)
	}
	// State's CurrentVersion should still be 1.0.0.
	if s.state.CurrentVersion != "1.0.0" {
		t.Errorf("CurrentVersion = %q, want 1.0.0 (rollback failed to update state)", s.state.CurrentVersion)
	}
}

func TestAgentRefusesUnverifiedPayload(t *testing.T) {
	skipOnWindows(t)
	s := newScenario(t, []string{"sh", "-c", "exit 0"}, &fakeVerifier{failWith: errVerify})
	err := s.agent.CheckOnce(context.Background())
	if err == nil {
		t.Fatal("expected verification error")
	}
	// No file should have been promoted.
	if _, err := os.Lstat(s.agent.Layout.CurrentSymlink()); err == nil {
		t.Error("current symlink should not exist after verification failure")
	}
	if s.state.CurrentVersion != "" {
		t.Errorf("CurrentVersion should be empty after verify fail; got %q", s.state.CurrentVersion)
	}
}

func TestAgentRefusesPayloadWithBadHash(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()

	// Server serves a manifest whose pinned hash doesn't match the served body.
	served := []byte("real bytes")
	mux := http.NewServeMux()
	mux.HandleFunc("/payload", func(w http.ResponseWriter, r *http.Request) { w.Write(served) })
	mux.HandleFunc("/bundle", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(manifest.Manifest{
			Name:              "demo",
			Version:           "1.0.0",
			PayloadURL:        srv.URL + "/payload",
			PayloadSHA256:     "0000000000000000000000000000000000000000000000000000000000000000",
			SigstoreBundleURL: srv.URL + "/bundle",
		})
	})

	cfg := config.Defaults()
	cfg.ManifestURL = srv.URL + "/manifest.json"
	cfg.StateDir = dir
	cfg.Trust.ExpectedIdentity = "id"
	cfg.Trust.ExpectedIssuer = "iss"
	cfg.HealthCheck.Command = []string{"sh", "-c", "exit 0"}

	st := state.New()
	a := New(&cfg, st, &fakeVerifier{}, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))

	err := a.CheckOnce(context.Background())
	if err == nil {
		t.Fatal("expected hash mismatch error")
	}
	if !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Errorf("error = %v, want SHA-256 mismatch", err)
	}
	// Nothing should be installed.
	if _, err := os.Stat(filepath.Join(dir, "payloads")); err == nil {
		// payloads/ should either not exist or be empty
		entries, _ := os.ReadDir(filepath.Join(dir, "payloads"))
		if len(entries) > 0 {
			t.Errorf("payloads dir should be empty, has %d entries", len(entries))
		}
	}
}

func TestAgentMarksFailureOnManifestError(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.ManifestURL = "http://127.0.0.1:1/no-route"
	cfg.StateDir = dir
	cfg.Trust.ExpectedIdentity = "id"
	cfg.Trust.ExpectedIssuer = "iss"
	cfg.HealthCheck.Command = []string{"sh", "-c", "exit 0"}

	st := state.New()
	a := New(&cfg, st, &fakeVerifier{}, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))

	err := a.CheckOnce(context.Background())
	if err == nil {
		t.Fatal("expected manifest fetch error")
	}
	if st.ConsecutiveFailures != 1 {
		t.Errorf("ConsecutiveFailures = %d, want 1", st.ConsecutiveFailures)
	}
	if st.LastError == "" {
		t.Error("LastError should be set after manifest failure")
	}
}

// errVerify is a sentinel for tests that want to simulate a sigstore
// verification failure.
var errVerify = &verifyError{"Rekor entry not found"}

type verifyError struct{ msg string }

func (e *verifyError) Error() string { return e.msg }
