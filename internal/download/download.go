// Package download streams an HTTP body to a destination file while
// computing SHA-256 on the way. The hash is checked at the end; if it
// doesn't match the expected value, the destination is removed and an
// error is returned. Designed to leave no half-installed file behind.
package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// MaxPayloadBytes caps the download size to defend against an attacker
// or misbehaving CDN serving a very large body. Operators with legitimately
// large payloads can override this in v0.2.
const MaxPayloadBytes = 512 << 20 // 512 MiB

// HTTPClient lets tests inject a fake.
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// ToFile downloads ``url`` to ``destPath`` while verifying SHA-256.
//
// Behavior:
//
//   - Writes to ``destPath + ".part"`` on a temp filesystem path.
//   - Streams body, computing SHA-256 on the fly.
//   - On HTTP non-2xx, returns an error and removes the partial file.
//   - On size > MaxPayloadBytes, errors out before writing too much.
//   - On hash mismatch, removes the partial file and returns ErrHashMismatch.
//   - On success, fsyncs and renames to the final path.
func ToFile(ctx context.Context, c HTTPClient, url, destPath, expectedSHA256 string) error {
	if c == nil {
		return errors.New("nil HTTP client")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o750); err != nil {
		return fmt.Errorf("ensure dest dir: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", "field-update-agent/0.1")

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("http GET: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("http %d", resp.StatusCode)
	}

	partPath := destPath + ".part"
	tmp, err := os.OpenFile(partPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return fmt.Errorf("open part file: %w", err)
	}
	cleanup := func() {
		tmp.Close()
		os.Remove(partPath)
	}

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, MaxPayloadBytes+1)
	tee := io.TeeReader(limited, hasher)

	written, err := io.Copy(tmp, tee)
	if err != nil {
		cleanup()
		return fmt.Errorf("write payload: %w", err)
	}
	if written > MaxPayloadBytes {
		cleanup()
		return fmt.Errorf("payload exceeds MaxPayloadBytes (%d)", MaxPayloadBytes)
	}

	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("fsync part file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(partPath)
		return fmt.Errorf("close part file: %w", err)
	}

	got := hex.EncodeToString(hasher.Sum(nil))
	if got != expectedSHA256 {
		os.Remove(partPath)
		return ErrHashMismatch{Expected: expectedSHA256, Actual: got}
	}

	if err := os.Rename(partPath, destPath); err != nil {
		os.Remove(partPath)
		return fmt.Errorf("rename part to dest: %w", err)
	}
	return nil
}

// ErrHashMismatch is returned when the streamed payload's SHA-256
// disagrees with what the manifest pinned.
type ErrHashMismatch struct {
	Expected string
	Actual   string
}

func (e ErrHashMismatch) Error() string {
	return fmt.Sprintf("payload SHA-256 mismatch: expected %s, got %s", e.Expected, e.Actual)
}
