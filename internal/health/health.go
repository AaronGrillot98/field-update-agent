// Package health runs the post-install probe configured by the operator
// and reports a structured result. The probe is a subprocess; if it
// exits with the expected code within the timeout, the install is kept.
// Anything else triggers a rollback.
package health

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// Result is a structured snapshot of one health check run. Both
// stdout and stderr are captured (truncated) for the agent's logs.
type Result struct {
	OK       bool
	ExitCode int
	Duration time.Duration
	Stdout   string
	Stderr   string
	Reason   string
}

// Runner executes a configured health-check command.
type Runner struct {
	Command          []string
	Timeout          time.Duration
	ExpectedExitCode int
	// Env adds environment variables to those inherited from the parent
	// process. Useful to pass the new payload's path as $UPDATE_PATH.
	Env []string
}

// Run executes the command. It is a hard error to run with an empty
// command list; otherwise the result reports OK iff the exit code
// equals the configured expected code, within the timeout.
func (r Runner) Run(ctx context.Context) Result {
	if len(r.Command) == 0 {
		return Result{Reason: "no health check command configured"}
	}
	if r.Timeout <= 0 {
		r.Timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()

	start := time.Now()
	cmd := exec.CommandContext(cctx, r.Command[0], r.Command[1:]...)
	if len(r.Env) > 0 {
		cmd.Env = append(cmd.Environ(), r.Env...)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	dur := time.Since(start)

	res := Result{
		Duration: dur,
		Stdout:   truncate(stdout.String(), 1024),
		Stderr:   truncate(stderr.String(), 1024),
		ExitCode: -1,
	}

	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		res.Reason = fmt.Sprintf("health check timed out after %s", r.Timeout)
		return res
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
	} else if err != nil {
		res.Reason = fmt.Sprintf("failed to run command: %v", err)
		return res
	} else {
		res.ExitCode = 0
	}

	if res.ExitCode == r.ExpectedExitCode {
		res.OK = true
		return res
	}
	res.Reason = fmt.Sprintf("exit code %d != expected %d", res.ExitCode, r.ExpectedExitCode)
	return res
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
