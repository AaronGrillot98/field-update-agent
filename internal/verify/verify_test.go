package verify

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type fakeVerifier struct {
	err   error
	calls int
}

func (f *fakeVerifier) VerifyArtifact(payloadPath, bundlePath string, p Policy) error {
	f.calls++
	return f.err
}

func writeBoth(t *testing.T) (payload, bundle string) {
	t.Helper()
	dir := t.TempDir()
	payload = filepath.Join(dir, "payload")
	bundle = filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(payload, []byte("data"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundle, []byte("{}"), 0o640); err != nil {
		t.Fatal(err)
	}
	return
}

func TestRunHappyPath(t *testing.T) {
	payload, bundle := writeBoth(t)
	v := &fakeVerifier{}
	res := Run(v, payload, bundle, Policy{ExpectedIdentity: "id", ExpectedIssuer: "iss"})
	if !res.OK {
		t.Errorf("expected OK, got reason %q", res.Reason)
	}
	if v.calls != 1 {
		t.Errorf("verifier called %d times, want 1", v.calls)
	}
}

func TestRunNilVerifierReports(t *testing.T) {
	res := Run(nil, "/x", "/y", Policy{ExpectedIdentity: "i", ExpectedIssuer: "j"})
	if res.OK || res.Reason == "" {
		t.Errorf("expected failure, got %+v", res)
	}
}

func TestRunMissingPayloadReports(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.json")
	os.WriteFile(bundle, []byte("{}"), 0o640)

	v := &fakeVerifier{}
	res := Run(v, filepath.Join(dir, "no-payload"), bundle, Policy{ExpectedIdentity: "i", ExpectedIssuer: "j"})
	if res.OK {
		t.Error("expected failure for missing payload")
	}
	if v.calls != 0 {
		t.Errorf("verifier should not be called when payload missing, called %d", v.calls)
	}
}

func TestRunMissingBundleReports(t *testing.T) {
	dir := t.TempDir()
	payload := filepath.Join(dir, "payload")
	os.WriteFile(payload, []byte("d"), 0o640)

	v := &fakeVerifier{}
	res := Run(v, payload, filepath.Join(dir, "no-bundle"), Policy{ExpectedIdentity: "i", ExpectedIssuer: "j"})
	if res.OK {
		t.Error("expected failure for missing bundle")
	}
}

func TestRunMissingPolicyReports(t *testing.T) {
	payload, bundle := writeBoth(t)
	v := &fakeVerifier{}

	res := Run(v, payload, bundle, Policy{}) // empty policy
	if res.OK {
		t.Error("expected failure for empty policy")
	}
	if v.calls != 0 {
		t.Error("verifier must not be called when policy is empty")
	}
}

func TestRunSurfacesVerifierError(t *testing.T) {
	payload, bundle := writeBoth(t)
	v := &fakeVerifier{err: errors.New("Rekor entry not found")}

	res := Run(v, payload, bundle, Policy{ExpectedIdentity: "i", ExpectedIssuer: "j"})
	if res.OK {
		t.Error("expected failure")
	}
	if res.Reason == "" || res.Reason != "Rekor entry not found" {
		t.Errorf("Reason = %q, want %q", res.Reason, "Rekor entry not found")
	}
}
