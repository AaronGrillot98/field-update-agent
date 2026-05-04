// Package verify checks a payload against a Sigstore (Fulcio + Rekor)
// bundle. Verification is delegated to ``sigstore-go`` for the real path;
// tests inject a fake ``Verifier`` so they don't have to talk to live
// Sigstore infrastructure.
package verify

import (
	"errors"
	"fmt"
	"os"
)

// Policy describes the signing identity that bundles must carry.
type Policy struct {
	ExpectedIdentity string
	ExpectedIssuer   string
}

// Verifier is the dependency boundary; the real implementation wraps
// sigstore-go, the test implementation returns canned results.
type Verifier interface {
	VerifyArtifact(payloadPath, bundlePath string, policy Policy) error
}

// VerifyResult captures whether the bundle verified and (if so) the
// identity that was bound to the cert. The agent doesn't need rich
// info — just yes/no with a reason — but we surface identity for logs.
type VerifyResult struct {
	OK       bool
	Identity string
	Issuer   string
	Reason   string
}

// Run is a thin orchestration helper that returns a structured result
// rather than a raw error. Callers log ``Reason`` on failure.
func Run(v Verifier, payloadPath, bundlePath string, policy Policy) VerifyResult {
	if v == nil {
		return VerifyResult{Reason: "no verifier configured"}
	}
	if _, err := os.Stat(payloadPath); err != nil {
		return VerifyResult{Reason: fmt.Sprintf("payload missing: %v", err)}
	}
	if _, err := os.Stat(bundlePath); err != nil {
		return VerifyResult{Reason: fmt.Sprintf("bundle missing: %v", err)}
	}
	if policy.ExpectedIdentity == "" || policy.ExpectedIssuer == "" {
		return VerifyResult{Reason: "policy identity/issuer not configured"}
	}

	if err := v.VerifyArtifact(payloadPath, bundlePath, policy); err != nil {
		return VerifyResult{Reason: err.Error()}
	}
	return VerifyResult{
		OK:       true,
		Identity: policy.ExpectedIdentity,
		Issuer:   policy.ExpectedIssuer,
	}
}

// ErrPolicyViolation is returned by the real verifier when the bundle
// verifies but the identity / issuer don't match policy.
var ErrPolicyViolation = errors.New("bundle identity does not match policy")
