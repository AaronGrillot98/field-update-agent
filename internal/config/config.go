// Package config loads the agent's TOML configuration. The schema is
// flat-ish with a few grouped sections (trust, health_check, network).
// Defaults are applied for fields the operator omits; required fields
// produce explicit errors.
package config

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// Duration wraps time.Duration with a TOML-friendly text unmarshaler.
// pelletier/go-toml/v2 doesn't auto-decode TOML strings ("5m", "30s")
// into time.Duration; this is the standard workaround.
type Duration time.Duration

// Std returns the underlying time.Duration for use elsewhere in the agent.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// UnmarshalText lets go-toml/v2 decode any string into a Duration.
func (d *Duration) UnmarshalText(b []byte) error {
	parsed, err := time.ParseDuration(string(b))
	if err != nil {
		return fmt.Errorf("parse duration %q: %w", string(b), err)
	}
	*d = Duration(parsed)
	return nil
}

// MarshalText is the inverse, used by ``status`` JSON output.
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(time.Duration(d).String()), nil
}

// Config is the operator-supplied configuration.
type Config struct {
	ManifestURL     string   `toml:"manifest_url"`
	StateDir        string   `toml:"state_dir"`
	PollInterval    Duration `toml:"poll_interval"`
	HTTPTimeout     Duration `toml:"http_timeout"`
	DownloadTimeout Duration `toml:"download_timeout"`

	Trust       TrustConfig       `toml:"trust"`
	HealthCheck HealthCheckConfig `toml:"health_check"`
	Network     NetworkConfig     `toml:"network"`
}

// TrustConfig describes the Sigstore identity that signed payloads must
// carry. Both fields are required.
type TrustConfig struct {
	ExpectedIdentity string `toml:"expected_identity"`
	ExpectedIssuer   string `toml:"expected_issuer"`
}

// HealthCheckConfig is the post-install probe.
type HealthCheckConfig struct {
	Command          []string `toml:"command"`
	Timeout          Duration `toml:"timeout"`
	ExpectedExitCode int      `toml:"expected_exit_code"`
}

// NetworkConfig controls polling backoff under DDIL.
type NetworkConfig struct {
	BackoffInitial    Duration `toml:"backoff_initial"`
	BackoffMax        Duration `toml:"backoff_max"`
	BackoffMultiplier float64  `toml:"backoff_multiplier"`
}

// Defaults returns a Config pre-filled with safe defaults. Operators only
// have to set the values that don't have sensible defaults (manifest URL,
// trust identity/issuer, health check command).
func Defaults() Config {
	return Config{
		StateDir:        "/var/lib/field-update-agent",
		PollInterval:    Duration(5 * time.Minute),
		HTTPTimeout:     Duration(30 * time.Second),
		DownloadTimeout: Duration(5 * time.Minute),
		HealthCheck: HealthCheckConfig{
			Timeout:          Duration(30 * time.Second),
			ExpectedExitCode: 0,
		},
		Network: NetworkConfig{
			BackoffInitial:    Duration(10 * time.Second),
			BackoffMax:        Duration(30 * time.Minute),
			BackoffMultiplier: 2.0,
		},
	}
}

// Load reads and parses a TOML file, applies defaults, and validates.
func Load(path string) (*Config, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return Parse(body)
}

// Parse parses TOML bytes into a Config. Exposed separately so tests
// don't have to touch the filesystem.
func Parse(body []byte) (*Config, error) {
	cfg := Defaults()
	if err := toml.Unmarshal(body, &cfg); err != nil {
		return nil, fmt.Errorf("parse toml: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// Validate returns the first violation found, or nil. Validation is
// intentionally strict — silent defaults for trust identity would let an
// operator deploy an agent that accepts any signed payload.
func (c *Config) Validate() error {
	if c.ManifestURL == "" {
		return errors.New("manifest_url is required")
	}
	if c.StateDir == "" {
		return errors.New("state_dir is required")
	}
	if c.PollInterval <= 0 {
		return errors.New("poll_interval must be > 0")
	}
	if c.HTTPTimeout <= 0 {
		return errors.New("http_timeout must be > 0")
	}
	if c.Trust.ExpectedIdentity == "" {
		return errors.New("trust.expected_identity is required (no default — set explicitly)")
	}
	if c.Trust.ExpectedIssuer == "" {
		return errors.New("trust.expected_issuer is required (no default — set explicitly)")
	}
	if len(c.HealthCheck.Command) == 0 {
		return errors.New("health_check.command must have at least one element")
	}
	if c.HealthCheck.Timeout <= 0 {
		return errors.New("health_check.timeout must be > 0")
	}
	if c.Network.BackoffInitial <= 0 {
		return errors.New("network.backoff_initial must be > 0")
	}
	if c.Network.BackoffMax < c.Network.BackoffInitial {
		return errors.New("network.backoff_max must be >= backoff_initial")
	}
	if c.Network.BackoffMultiplier < 1.0 {
		return errors.New("network.backoff_multiplier must be >= 1.0")
	}
	return nil
}
