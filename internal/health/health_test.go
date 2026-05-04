package health

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

// shellCmd returns a command that invokes the platform's shell with the
// given snippet. Keeps tests portable across Linux + Windows runners.
func shellCmd(snippet string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd.exe", "/C", snippet}
	}
	return []string{"sh", "-c", snippet}
}

func TestRunReportsOKOnExpectedExitCode(t *testing.T) {
	r := Runner{
		Command:          shellCmd("exit 0"),
		Timeout:          5 * time.Second,
		ExpectedExitCode: 0,
	}
	res := r.Run(context.Background())
	if !res.OK {
		t.Errorf("expected OK, got %+v", res)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
}

func TestRunReportsFailureOnUnexpectedExitCode(t *testing.T) {
	r := Runner{
		Command:          shellCmd("exit 42"),
		Timeout:          5 * time.Second,
		ExpectedExitCode: 0,
	}
	res := r.Run(context.Background())
	if res.OK {
		t.Error("expected failure")
	}
	if res.ExitCode != 42 {
		t.Errorf("ExitCode = %d, want 42", res.ExitCode)
	}
	if !strings.Contains(res.Reason, "exit code 42") {
		t.Errorf("Reason = %q, want exit code mention", res.Reason)
	}
}

func TestRunReportsTimeout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleep not portable; covered on linux")
	}
	// Invoke sleep directly. `sh -c "sleep 5"` would make sleep a grandchild
	// that inherits stdout pipes; SIGKILL on sh leaves Wait() blocked until
	// the grandchild exits naturally — known Go exec gotcha.
	r := Runner{
		Command:          []string{"sleep", "5"},
		Timeout:          200 * time.Millisecond,
		ExpectedExitCode: 0,
	}
	start := time.Now()
	res := r.Run(context.Background())
	if res.OK {
		t.Error("expected timeout failure")
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("Run took %v, expected to abort near timeout", time.Since(start))
	}
	if !strings.Contains(res.Reason, "timed out") {
		t.Errorf("Reason = %q, want 'timed out'", res.Reason)
	}
}

func TestRunRequiresCommand(t *testing.T) {
	r := Runner{Command: nil, Timeout: time.Second}
	res := r.Run(context.Background())
	if res.OK {
		t.Error("expected failure for empty command")
	}
}

func TestRunCapturesStdoutAndStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("redirect syntax differs")
	}
	r := Runner{
		Command:          []string{"sh", "-c", "echo out; echo err 1>&2"},
		Timeout:          5 * time.Second,
		ExpectedExitCode: 0,
	}
	res := r.Run(context.Background())
	if !res.OK {
		t.Fatalf("Run: %+v", res)
	}
	if !strings.Contains(res.Stdout, "out") {
		t.Errorf("Stdout = %q, want 'out'", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "err") {
		t.Errorf("Stderr = %q, want 'err'", res.Stderr)
	}
}

func TestRunPropagatesEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("var syntax differs")
	}
	r := Runner{
		Command:          []string{"sh", "-c", "echo $UPDATE_PATH"},
		Timeout:          5 * time.Second,
		ExpectedExitCode: 0,
		Env:              []string{"UPDATE_PATH=/var/lib/agent/payloads/1.2.3/payload"},
	}
	res := r.Run(context.Background())
	if !res.OK {
		t.Fatalf("Run: %+v", res)
	}
	if !strings.Contains(res.Stdout, "/var/lib/agent/payloads/1.2.3/payload") {
		t.Errorf("Stdout did not echo $UPDATE_PATH: %q", res.Stdout)
	}
}
