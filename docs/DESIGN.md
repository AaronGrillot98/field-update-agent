# field-update-agent — design

A small Go agent that keeps a forward-deployed device updated against a
central distribution point under DDIL conditions (Denied / Disrupted /
Intermittent / Low-bandwidth).

## Goals

1. **Cryptographic update integrity.** Every payload installed must verify
   against a Sigstore (Fulcio + Rekor) bundle signed by a configured
   identity. Hash, signature, and identity all checked.
2. **Atomic installs with automatic rollback.** A failed health check
   reverts the device to the previous known-good payload without operator
   intervention.
3. **Survives loss of link.** Polling errors don't crash the agent, don't
   reset state, and don't damage the device. The agent comes back to
   exactly where it left off after a reboot or 30-day blackout.
4. **Single static binary, ARM-cross-compilable.** No interpreter, no
   runtime deps, no CGO. Deployable to a Sentry-class device by `scp`.
5. **Observable.** Structured JSON logs, an `agent status` subcommand
   that prints state without running the loop.

## Non-goals (v0.1)

- mTLS to the manifest endpoint — caller can put it behind a reverse proxy.
- Multi-payload management on a single device — one agent, one payload.
- Encryption of state at rest — disk encryption is the deployer's job.
- Web UI / metrics endpoint — `agent status` + JSON logs are enough.

## Threat model

| Threat | Mitigation |
|---|---|
| Tampered payload in transit | Sigstore bundle verification + manifest-pinned SHA-256. Both must agree. |
| Compromised distribution server | Sigstore identity check. The server cannot mint a Fulcio cert binding to the configured workflow without compromising the OIDC identity. |
| Replay of an old (vulnerable) version | Strict version comparison (semver-aware). Downgrades require explicit `agent rollback` or `--allow-downgrade`. |
| Tampered local state | State is checksum-protected; corruption forces a reset to a clean install rather than silent boot of arbitrary content. |
| Health-check kill chain | Health check runs as a configurable user with a configurable timeout; default is non-root. |
| Attacker swaps the binary on disk | Out of scope for this agent — disk integrity belongs to the OS / TPM / Secure Boot story. |

## DDIL cases that must work

1. **Manifest URL unreachable.** Backoff and retry; never enter a tight loop.
2. **Manifest fetched, payload URL unreachable.** Same as above; existing version stays running.
3. **Payload partially downloaded.** Discard, retry from byte 0. (v0.2: HTTP Range resume.)
4. **Payload SHA mismatch.** Discard, log, do not install.
5. **Sigstore verification fails.** Discard, log, do not install.
6. **Health check times out.** Treat as fail; revert.
7. **Health check exits non-zero.** Revert.
8. **Reboot mid-install.** State carries an `install_in_progress` flag. On startup the agent finds this and either completes the swap or reverts.
9. **Clock skew makes signatures look "from the future."** Sigstore TUF root fetch handles this; we accept up to N minutes of skew.
10. **Disk full during download.** Pre-flight free-space check; abort cleanly.

## Lifecycle of a successful update

```text
poll → 200 OK manifest → manifest.version > state.current_version
     → download payload → SHA matches → bundle verifies → identity matches
     → write payload to staging dir → fsync
     → atomic rename: current → previous, staging → current
     → run health check (timeout T)
     → exit 0 within T → state.current_version = manifest.version, state.previous = old
     → exit !=0 OR timeout → atomic rename back, state.last_error = ...
```

## State file format

JSON, written via temp file + rename. SHA-256 of the file is computed and
stored in a sidecar `state.json.sha256`; mismatches force a state reset.

```json
{
  "schema_version": 1,
  "current_version": "1.2.3",
  "current_path": "/var/lib/field-update-agent/payloads/1.2.3/payload",
  "current_installed_at": "2026-05-03T18:00:00Z",
  "previous_version": "1.2.2",
  "previous_path": "/var/lib/field-update-agent/payloads/1.2.2/payload",
  "last_check_at": "2026-05-03T20:05:00Z",
  "last_successful_check_at": "2026-05-03T20:05:00Z",
  "consecutive_failures": 0,
  "last_error": "",
  "install_in_progress": false
}
```

## Manifest format

JSON, served over HTTPS. The agent fetches one URL.

```json
{
  "name": "talonedge-edge-agent",
  "version": "1.2.3",
  "released_at": "2026-05-03T18:00:00Z",
  "payload_url": "https://example.com/talonedge-edge-agent-1.2.3.bin",
  "payload_sha256": "abc123…",
  "sigstore_bundle_url": "https://example.com/talonedge-edge-agent-1.2.3.sigstore.bundle.json",
  "release_notes_url": "https://github.com/AaronGrillot98/TalonEdge-Secure-Deploy/releases/tag/v1.2.3"
}
```

## Config file (TOML)

```toml
manifest_url       = "https://updates.example.com/talonedge/manifest.json"
state_dir          = "/var/lib/field-update-agent"
poll_interval      = "5m"
http_timeout       = "30s"
download_timeout   = "5m"

[trust]
expected_identity  = "https://github.com/AaronGrillot98/TalonEdge-Secure-Deploy/.github/workflows/deploy-aws.yml@refs/heads/main"
expected_issuer    = "https://token.actions.githubusercontent.com"

[health_check]
command            = ["/usr/local/bin/talonedge", "--health"]
timeout            = "30s"
expected_exit_code = 0

[network]
backoff_initial    = "10s"
backoff_max        = "30m"
backoff_multiplier = 2.0
```

## Subcommands

| Cmd | What |
|---|---|
| `agent run` | Daemon mode: poll loop until SIGTERM. |
| `agent check` | One-shot: poll once, install if newer, exit. Useful for systemd timers. |
| `agent status` | Print state JSON + last health check, exit. |
| `agent rollback` | Manual revert to `previous_version`. |
