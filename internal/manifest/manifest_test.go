package manifest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const goodManifest = `{
  "name": "talonedge",
  "version": "1.2.3",
  "payload_url": "https://example.com/talonedge-1.2.3.bin",
  "payload_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "sigstore_bundle_url": "https://example.com/talonedge-1.2.3.bundle.json"
}`

func TestFetchHappyPath(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(goodManifest))
	}))
	defer srv.Close()

	m, err := Fetch(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if m.Version != "1.2.3" {
		t.Errorf("Version = %q, want 1.2.3", m.Version)
	}
}

func TestFetchRejectsNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := Fetch(context.Background(), srv.Client(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected HTTP 500 error, got %v", err)
	}
}

func TestFetchRejectsOversizeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		// 2 MiB of zeros — over the 1 MiB cap.
		w.Write(make([]byte, 2<<20))
	}))
	defer srv.Close()

	_, err := Fetch(context.Background(), srv.Client(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("expected size-limit error, got %v", err)
	}
}

func TestFetchRejectsInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not json"))
	}))
	defer srv.Close()

	_, err := Fetch(context.Background(), srv.Client(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "parse") {
		t.Fatalf("expected parse error, got %v", err)
	}
}

func TestValidateRequiresAllCriticalFields(t *testing.T) {
	cases := map[string]string{
		"name":                strings.Replace(goodManifest, `"name": "talonedge",`, "", 1),
		"version":             strings.Replace(goodManifest, `"version": "1.2.3",`, "", 1),
		"payload_url":         strings.Replace(goodManifest, `"payload_url": "https://example.com/talonedge-1.2.3.bin",`, "", 1),
		"payload_sha256":      strings.Replace(goodManifest, `"payload_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",`, "", 1),
		"sigstore_bundle_url": strings.Replace(goodManifest, `"sigstore_bundle_url": "https://example.com/talonedge-1.2.3.bundle.json"`, "", 1),
	}
	for missingField, body := range cases {
		t.Run("missing_"+missingField, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(body))
			}))
			defer srv.Close()
			_, err := Fetch(context.Background(), srv.Client(), srv.URL)
			if err == nil {
				t.Fatalf("expected error for missing %s", missingField)
			}
		})
	}
}

func TestValidateRejectsBadShaLength(t *testing.T) {
	body := strings.Replace(goodManifest,
		`"payload_sha256": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"`,
		`"payload_sha256": "tooshort"`, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()
	_, err := Fetch(context.Background(), srv.Client(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "64 hex chars") {
		t.Fatalf("expected sha length error, got %v", err)
	}
}

func TestCompareSemverCases(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"1.0.0", "1.0.1", -1},
		{"1.0.1", "1.0.0", 1},
		{"1.0.0", "0.9.9", 1},
		{"v1.0.0", "1.0.0", 0},
		{"2.0.0", "1.99.99", 1},
		{"1.0.0-rc1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc1", 1},
	}
	for _, c := range cases {
		got := Compare(c.a, c.b)
		if got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestIsNewerEmptyCurrentAlwaysReturnsTrue(t *testing.T) {
	if !IsNewer("0.0.1", "") {
		t.Error("IsNewer should return true when current is empty")
	}
}

func TestIsNewerEqualReturnsFalse(t *testing.T) {
	if IsNewer("1.0.0", "1.0.0") {
		t.Error("IsNewer should return false for equal versions")
	}
}
