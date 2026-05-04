package verify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// CosignVerifier shells out to the ``cosign`` binary to verify a Sigstore
// bundle against a payload. cosign's ``verify-blob`` command is well-known,
// stable, and the same binary used by TalonEdge in CI to produce the
// bundles this agent consumes.
//
// Pros:  one external dep, but cosign is a single static binary itself.
// Pros:  the verification logic lives in cosign, which is upstream-maintained.
// Cons:  every verify pays a process-fork cost (~50–150 ms).
//
// v0.2 will add a pure-Go path using sigstore-go; CosignVerifier is the
// v0.1 default.
type CosignVerifier struct {
	// Binary is the path to the cosign executable. Empty means "cosign on PATH".
	Binary string
	// Timeout caps each verify call. Zero uses 60s.
	Timeout time.Duration
}

// VerifyArtifact runs cosign verify-blob with the configured policy. A
// non-zero exit code from cosign is treated as a verification failure.
func (c *CosignVerifier) VerifyArtifact(payloadPath, bundlePath string, p Policy) error {
	bin := c.Binary
	if bin == "" {
		bin = "cosign"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return fmt.Errorf("cosign not found on PATH: %w", err)
	}
	if p.ExpectedIdentity == "" || p.ExpectedIssuer == "" {
		return errors.New("policy identity/issuer required")
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "verify-blob",
		"--bundle", bundlePath,
		"--certificate-identity", p.ExpectedIdentity,
		"--certificate-oidc-issuer", p.ExpectedIssuer,
		payloadPath,
	)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		// cosign writes its verification verdict to stderr. Surface a
		// trimmed copy in the error so the agent's logs explain why.
		msg := stderr.String()
		if len(msg) > 1024 {
			msg = msg[:1024] + "…"
		}
		return fmt.Errorf("cosign verify-blob failed: %w; stderr: %s", err, msg)
	}
	return nil
}
