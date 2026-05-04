package config

import (
	"strings"
	"testing"
	"time"
)

const validMinimal = `
manifest_url      = "https://updates.example.com/manifest.json"
state_dir         = "/var/lib/field-update-agent"

[trust]
expected_identity = "https://github.com/x/y/.github/workflows/deploy.yml@refs/heads/main"
expected_issuer   = "https://token.actions.githubusercontent.com"

[health_check]
command = ["/usr/local/bin/app", "--health"]
`

func TestParseAppliesDefaults(t *testing.T) {
	cfg, err := Parse([]byte(validMinimal))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.PollInterval.Std() != 5*time.Minute {
		t.Errorf("PollInterval = %v, want 5m default", cfg.PollInterval)
	}
	if cfg.HealthCheck.Timeout.Std() != 30*time.Second {
		t.Errorf("HealthCheck.Timeout = %v, want 30s default", cfg.HealthCheck.Timeout)
	}
	if cfg.Network.BackoffMultiplier != 2.0 {
		t.Errorf("BackoffMultiplier = %v, want 2.0 default", cfg.Network.BackoffMultiplier)
	}
}

// withOverrides composes TOML by prepending top-level overrides BEFORE any
// section header. In TOML, keys after a section header are scoped to that
// section, so order matters.
func withOverrides(top, sections string) string {
	return top + "\n" + sections
}

func TestParseRespectsOperatorOverrides(t *testing.T) {
	body := withOverrides(`
manifest_url       = "https://updates.example.com/manifest.json"
state_dir          = "/var/lib/field-update-agent"
poll_interval      = "1m"
http_timeout       = "10s"
`, `
[trust]
expected_identity = "https://github.com/x/y/.github/workflows/deploy.yml@refs/heads/main"
expected_issuer   = "https://token.actions.githubusercontent.com"

[health_check]
command = ["/usr/local/bin/app", "--health"]

[network]
backoff_initial    = "5s"
backoff_max        = "1h"
backoff_multiplier = 3.0
`)
	cfg, err := Parse([]byte(body))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.PollInterval.Std() != time.Minute {
		t.Errorf("PollInterval = %v, want 1m", cfg.PollInterval)
	}
	if cfg.HTTPTimeout.Std() != 10*time.Second {
		t.Errorf("HTTPTimeout = %v, want 10s", cfg.HTTPTimeout)
	}
	if cfg.Network.BackoffMultiplier != 3.0 {
		t.Errorf("BackoffMultiplier = %v, want 3.0", cfg.Network.BackoffMultiplier)
	}
}

func TestValidateRejectsEmptyManifestURL(t *testing.T) {
	body := strings.Replace(validMinimal,
		`manifest_url      = "https://updates.example.com/manifest.json"`, "", 1)
	_, err := Parse([]byte(body))
	if err == nil || !strings.Contains(err.Error(), "manifest_url") {
		t.Fatalf("expected manifest_url error, got %v", err)
	}
}

func TestValidateRejectsEmptyTrustIdentity(t *testing.T) {
	body := strings.Replace(validMinimal,
		`expected_identity = "https://github.com/x/y/.github/workflows/deploy.yml@refs/heads/main"`,
		`expected_identity = ""`, 1)
	_, err := Parse([]byte(body))
	if err == nil || !strings.Contains(err.Error(), "expected_identity") {
		t.Fatalf("expected expected_identity error, got %v", err)
	}
}

func TestValidateRejectsEmptyHealthCheckCommand(t *testing.T) {
	body := strings.Replace(validMinimal,
		`command = ["/usr/local/bin/app", "--health"]`,
		`command = []`, 1)
	_, err := Parse([]byte(body))
	if err == nil || !strings.Contains(err.Error(), "health_check.command") {
		t.Fatalf("expected health_check.command error, got %v", err)
	}
}

func TestValidateRejectsZeroPollInterval(t *testing.T) {
	body := withOverrides(`
manifest_url      = "https://updates.example.com/manifest.json"
state_dir         = "/var/lib/agent"
poll_interval     = "0s"
`, `
[trust]
expected_identity = "id"
expected_issuer   = "iss"

[health_check]
command = ["/x"]
`)
	_, err := Parse([]byte(body))
	if err == nil || !strings.Contains(err.Error(), "poll_interval") {
		t.Fatalf("expected poll_interval error, got %v", err)
	}
}

func TestValidateRejectsBackoffMaxLessThanInitial(t *testing.T) {
	body := validMinimal + `
[network]
backoff_initial    = "1m"
backoff_max        = "10s"
backoff_multiplier = 2.0
`
	_, err := Parse([]byte(body))
	if err == nil || !strings.Contains(err.Error(), "backoff_max") {
		t.Fatalf("expected backoff_max error, got %v", err)
	}
}

func TestValidateRejectsBackoffMultiplierBelowOne(t *testing.T) {
	body := validMinimal + `
[network]
backoff_multiplier = 0.5
`
	_, err := Parse([]byte(body))
	if err == nil || !strings.Contains(err.Error(), "backoff_multiplier") {
		t.Fatalf("expected backoff_multiplier error, got %v", err)
	}
}
