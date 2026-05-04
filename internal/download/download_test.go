package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestDownloadHappyPath(t *testing.T) {
	body := []byte("hello field agent")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "payload")
	err := ToFile(context.Background(), srv.Client(), srv.URL, dst, sha(body))
	if err != nil {
		t.Fatalf("ToFile: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(body) {
		t.Errorf("payload bytes != expected")
	}
}

func TestDownloadHashMismatchRemovesPartFile(t *testing.T) {
	body := []byte("tampered content")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dst := filepath.Join(dir, "payload")
	wrongSha := sha([]byte("what we expected"))

	err := ToFile(context.Background(), srv.Client(), srv.URL, dst, wrongSha)
	var hm ErrHashMismatch
	if !errors.As(err, &hm) {
		t.Fatalf("expected ErrHashMismatch, got %v", err)
	}

	// Neither the final dest nor the .part file should exist.
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("dest file should not exist after hash mismatch")
	}
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Errorf(".part file should be removed after hash mismatch")
	}
}

func TestDownloadHTTPErrorCleansUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "payload")
	err := ToFile(context.Background(), srv.Client(), srv.URL, dst, sha([]byte("x")))
	if err == nil {
		t.Fatal("expected HTTP error, got nil")
	}
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Errorf("dest should not exist on HTTP error, got %v", statErr)
	}
}

func TestDownloadCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Block forever — the test cancels the context.
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dst := filepath.Join(t.TempDir(), "payload")

	err := ToFile(ctx, srv.Client(), srv.URL, dst, sha([]byte("x")))
	if err == nil {
		t.Fatal("expected error from cancelled context, got nil")
	}
}
