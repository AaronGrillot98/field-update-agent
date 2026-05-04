// Package agent ties the other modules together. The Agent runs a tick
// loop: fetch manifest, compare versions, download + verify + install +
// health-check + maybe rollback, persist state, sleep, repeat.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/AaronGrillot98/field-update-agent/internal/config"
	"github.com/AaronGrillot98/field-update-agent/internal/download"
	"github.com/AaronGrillot98/field-update-agent/internal/health"
	"github.com/AaronGrillot98/field-update-agent/internal/install"
	"github.com/AaronGrillot98/field-update-agent/internal/manifest"
	"github.com/AaronGrillot98/field-update-agent/internal/state"
	"github.com/AaronGrillot98/field-update-agent/internal/verify"
)

// Agent owns the update lifecycle.
type Agent struct {
	Config   *config.Config
	State    *state.State
	HTTP     *http.Client
	Verifier verify.Verifier
	Layout   install.Layout
	Logger   *slog.Logger
	Now      func() time.Time // injectable for tests
}

// New builds an Agent from a loaded config and existing state.
func New(cfg *config.Config, st *state.State, v verify.Verifier, log *slog.Logger) *Agent {
	if log == nil {
		log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	}
	return &Agent{
		Config:   cfg,
		State:    st,
		HTTP:     &http.Client{Timeout: cfg.HTTPTimeout.Std()},
		Verifier: v,
		Layout:   install.Layout{StateDir: cfg.StateDir},
		Logger:   log,
		Now:      time.Now,
	}
}

// CheckOnce runs a single update cycle and returns the result. It does
// not loop. Used by ``agent check`` and as the body of the daemon loop.
func (a *Agent) CheckOnce(ctx context.Context) error {
	now := a.Now()

	m, err := manifest.Fetch(ctx, a.HTTP, a.Config.ManifestURL)
	if err != nil {
		a.Logger.Warn("manifest fetch failed", "err", err)
		a.State.MarkCheckResult(now, err)
		return err
	}

	if !manifest.IsNewer(m.Version, a.State.CurrentVersion) {
		a.Logger.Debug("no update needed",
			"current", a.State.CurrentVersion, "remote", m.Version)
		a.State.MarkCheckResult(now, nil)
		return nil
	}

	a.Logger.Info("update available",
		"current", a.State.CurrentVersion, "next", m.Version, "name", m.Name)

	if err := a.applyUpdate(ctx, m, now); err != nil {
		a.Logger.Error("update failed", "err", err, "version", m.Version)
		a.State.MarkCheckResult(now, err)
		return err
	}

	a.State.MarkCheckResult(now, nil)
	return nil
}

func (a *Agent) applyUpdate(ctx context.Context, m *manifest.Manifest, now time.Time) error {
	// Stage download to a working directory, then verify, then install.
	workDir := filepath.Join(a.Config.StateDir, ".work")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		return fmt.Errorf("create work dir: %w", err)
	}
	stagedPayload := filepath.Join(workDir, "payload-"+m.Version+".part")
	stagedBundle := filepath.Join(workDir, "bundle-"+m.Version+".json")
	defer os.Remove(stagedPayload)
	defer os.Remove(stagedBundle)

	dlCtx, cancel := context.WithTimeout(ctx, a.Config.DownloadTimeout.Std())
	defer cancel()

	if err := download.ToFile(dlCtx, a.HTTP, m.PayloadURL, stagedPayload, m.PayloadSHA256); err != nil {
		return fmt.Errorf("download payload: %w", err)
	}

	if err := downloadBundle(dlCtx, a.HTTP, m.SigstoreBundleURL, stagedBundle); err != nil {
		return fmt.Errorf("download bundle: %w", err)
	}

	res := verify.Run(a.Verifier, stagedPayload, stagedBundle, verify.Policy{
		ExpectedIdentity: a.Config.Trust.ExpectedIdentity,
		ExpectedIssuer:   a.Config.Trust.ExpectedIssuer,
	})
	if !res.OK {
		return fmt.Errorf("verify: %s", res.Reason)
	}
	a.Logger.Info("payload verified",
		"version", m.Version, "identity", res.Identity, "issuer", res.Issuer)

	// Mark install in progress so a crash mid-swap can be detected.
	a.State.InstallInProgress = true
	a.State.InstallInProgressAt = now
	a.State.InstallInProgressTarget = m.Version
	if err := state.Save(a.Config.StateDir, a.State); err != nil {
		return fmt.Errorf("persist install-in-progress: %w", err)
	}

	versionedPath, err := a.Layout.Stage(stagedPayload, m.Version)
	if err != nil {
		return fmt.Errorf("stage to versioned path: %w", err)
	}

	previousPath := a.State.CurrentPath
	if err := a.Layout.Promote(versionedPath); err != nil {
		return fmt.Errorf("promote symlink: %w", err)
	}

	// Run health check against the new symlink target.
	hr := health.Runner{
		Command:          a.Config.HealthCheck.Command,
		Timeout:          a.Config.HealthCheck.Timeout.Std(),
		ExpectedExitCode: a.Config.HealthCheck.ExpectedExitCode,
		Env:              []string{"UPDATE_PATH=" + a.Layout.CurrentSymlink()},
	}
	hres := hr.Run(ctx)
	if !hres.OK {
		a.Logger.Error("health check failed; rolling back",
			"reason", hres.Reason, "exit_code", hres.ExitCode)
		if previousPath != "" {
			if rbErr := a.Layout.Rollback(previousPath); rbErr != nil {
				a.Logger.Error("rollback failed", "err", rbErr)
				return fmt.Errorf("health check failed and rollback failed: %v / %w", hres.Reason, rbErr)
			}
			a.Logger.Info("rolled back",
				"to_version", a.State.PreviousVersion, "to_path", previousPath)
		}
		return fmt.Errorf("health check failed: %s", hres.Reason)
	}

	a.State.PromoteInstall(m.Version, versionedPath, now)
	if err := state.Save(a.Config.StateDir, a.State); err != nil {
		return fmt.Errorf("persist promoted state: %w", err)
	}

	a.Logger.Info("update applied",
		"version", m.Version, "path", versionedPath, "duration_ms", hres.Duration.Milliseconds())
	return nil
}

// downloadBundle is a one-shot fetch of the JSON Sigstore bundle.
// Bundles are small (< 10 KiB typically); we don't need streaming /
// resumable download for them.
func downloadBundle(ctx context.Context, c *http.Client, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "field-update-agent/0.1")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	defer f.Close()
	const maxBundleBytes = 1 << 20 // 1 MiB; bundles are usually < 10 KiB
	if _, err := f.ReadFrom(http.MaxBytesReader(nil, resp.Body, maxBundleBytes)); err != nil {
		return err
	}
	return f.Sync()
}

// Run executes CheckOnce on a ticker until the context is cancelled.
// Errors are logged but never break the loop — the agent runs forever
// until told to stop.
func (a *Agent) Run(ctx context.Context) error {
	a.Logger.Info("agent starting",
		"manifest_url", a.Config.ManifestURL,
		"state_dir", a.Config.StateDir,
		"poll_interval", a.Config.PollInterval)

	ticker := time.NewTicker(a.Config.PollInterval.Std())
	defer ticker.Stop()

	// Run an immediate first check so the agent doesn't sit idle for
	// a full poll_interval after start.
	a.tick(ctx)

	for {
		select {
		case <-ctx.Done():
			a.Logger.Info("agent shutting down", "reason", ctx.Err())
			return ctx.Err()
		case <-ticker.C:
			a.tick(ctx)
		}
	}
}

func (a *Agent) tick(ctx context.Context) {
	if err := a.CheckOnce(ctx); err != nil {
		// Persist the failure counter; the next tick may succeed.
		_ = state.Save(a.Config.StateDir, a.State)
		return
	}
	_ = state.Save(a.Config.StateDir, a.State)
}
