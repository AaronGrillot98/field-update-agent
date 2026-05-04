// Package manifest fetches and compares update manifests. The manifest
// is JSON served over HTTPS; one URL points at everything else (payload,
// bundle, version).
package manifest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// Manifest is the JSON shape served by the distribution endpoint.
type Manifest struct {
	Name              string    `json:"name"`
	Version           string    `json:"version"`
	ReleasedAt        time.Time `json:"released_at,omitempty"`
	PayloadURL        string    `json:"payload_url"`
	PayloadSHA256     string    `json:"payload_sha256"`
	SigstoreBundleURL string    `json:"sigstore_bundle_url"`
	ReleaseNotesURL   string    `json:"release_notes_url,omitempty"`
}

// Validate returns the first structural problem with the manifest.
func (m *Manifest) Validate() error {
	if m.Name == "" {
		return errors.New("manifest: name is required")
	}
	if m.Version == "" {
		return errors.New("manifest: version is required")
	}
	if !semver.IsValid(NormalizeVersion(m.Version)) {
		return fmt.Errorf("manifest: version %q is not valid semver", m.Version)
	}
	if m.PayloadURL == "" {
		return errors.New("manifest: payload_url is required")
	}
	if m.PayloadSHA256 == "" {
		return errors.New("manifest: payload_sha256 is required")
	}
	if len(m.PayloadSHA256) != 64 {
		return fmt.Errorf("manifest: payload_sha256 must be 64 hex chars, got %d", len(m.PayloadSHA256))
	}
	if m.SigstoreBundleURL == "" {
		return errors.New("manifest: sigstore_bundle_url is required")
	}
	return nil
}

// Fetcher is the minimal HTTP behavior the package needs. The real type
// is *http.Client, but tests substitute a fake.
type Fetcher interface {
	Do(req *http.Request) (*http.Response, error)
}

// Fetch retrieves the manifest at ``url`` using ``f`` (typically
// *http.Client). The body is size-limited to defend against an attacker
// or misconfigured CDN serving a giant blob in place of the manifest.
const maxManifestBytes = 1 << 20 // 1 MiB — generous; real manifests are < 2 KiB

func Fetch(ctx context.Context, f Fetcher, url string) (*Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "field-update-agent/0.1")

	resp, err := f.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch manifest: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("manifest HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read manifest body: %w", err)
	}
	if len(body) > maxManifestBytes {
		return nil, fmt.Errorf("manifest body > %d bytes", maxManifestBytes)
	}

	m := &Manifest{}
	if err := json.Unmarshal(body, m); err != nil {
		return nil, fmt.Errorf("parse manifest JSON: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// Compare returns:
//
//	-1 if a < b (a is older)
//	 0 if a == b
//	+1 if a > b (a is newer)
//
// Versions without a "v" prefix are normalized; pre-release tags are
// compared per semver rules.
func Compare(a, b string) int {
	return semver.Compare(NormalizeVersion(a), NormalizeVersion(b))
}

// NormalizeVersion adds a leading "v" if the input doesn't have one. The
// golang.org/x/mod/semver package requires the prefix; humans rarely write it.
func NormalizeVersion(v string) string {
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		return "v" + v
	}
	return v
}

// IsNewer reports whether ``manifestVersion`` is strictly greater than
// ``currentVersion``. Empty current means "never installed" → always newer.
func IsNewer(manifestVersion, currentVersion string) bool {
	if currentVersion == "" {
		return true
	}
	return Compare(manifestVersion, currentVersion) > 0
}
