# field-update-agent

> A Sigstore-verifying update agent for forward-deployed devices. Single static Go binary, ARM-cross-compilable, designed for DDIL conditions (Denied / Disrupted / Intermittent / Low-bandwidth).

`field-update-agent` is the third piece of a connected portfolio:

```text
TalonEdge-Secure-Deploy   (CI signs)        →
sarif-merge               (CI consolidates findings) →
field-update-agent        (field consumes signed artifacts)
```

TalonEdge produces Sigstore-signed payloads in CI. This agent runs on a
forward-deployed device, polls a manifest URL on a configurable interval,
verifies each new payload against a configured signing identity (Fulcio +
Rekor), atomically swaps it in, runs a post-install health check, and
auto-rolls-back if the health check fails. State survives reboots and
30-day blackouts.

## Install

```bash
# From source (cross-compile to your target):
GOOS=linux GOARCH=arm64 go build -o field-update-agent ./cmd/agent
scp field-update-agent edge-device:/usr/local/bin/

# Then on the device:
sudo cp examples/agent.toml /etc/field-update-agent.toml
sudo systemctl enable --now field-update-agent.service
```

The agent is one static binary. Its only runtime requirement on the
device is a `cosign` binary (also a static Go binary) for Sigstore bundle
verification. v0.2 will replace the cosign shellout with a pure-Go
sigstore-go integration.

## Subcommands

```text
field-update-agent run        Daemon mode: poll until SIGTERM
field-update-agent check      One-shot: poll once, install if newer, exit
field-update-agent status     Print state JSON
field-update-agent rollback   Manually revert to previous version
field-update-agent version    Print version
```

## Configuration

TOML at `/etc/field-update-agent.toml`. See [`examples/agent.toml`](examples/agent.toml).

## DDIL behavior

The agent is built around the assumption that the link to HQ is unreliable.

| Failure mode | What the agent does |
|---|---|
| Manifest URL unreachable | Increments `consecutive_failures`, sleeps, retries on next tick. State unchanged. |
| Manifest fetched, payload URL unreachable | Same. The currently-installed version keeps running. |
| Partial payload download | The `.part` file is removed; nothing is installed. |
| SHA-256 mismatch on payload | The `.part` file is removed; logs the mismatch with both digests. |
| Sigstore verification fails | Payload is removed; logs the cosign verdict. |
| Identity mismatch (right signature, wrong signer) | Treated as verification failure. |
| Health check times out or exits non-zero | Atomic rollback to previous version. State records the failure. |
| Reboot mid-install | `install_in_progress` flag in state lets the next start detect and reconcile. |
| Disk full mid-download | `io.Copy` errors out; `.part` file removed. |
| Clock skew makes Sigstore signature look "from the future" | Sigstore's TUF-rooted trust handles up to its configured drift; cosign reports a clear error. |

See [docs/DESIGN.md](docs/DESIGN.md) for the full threat model and per-failure trace.

## State layout

```text
<state_dir>/
├── state.json                  durable agent state
├── state.json.sha256           tamper-detection sidecar
├── current → payloads/<v>/payload   atomically-swapped symlink
└── payloads/
    ├── 1.0.0/payload
    ├── 1.1.0/payload
    └── 1.2.0/payload           kept for rollback; older pruned
```

## Development

```bash
go test ./...                  # 50+ tests covering every module
go test -race ./...            # race detector clean
go build ./cmd/agent           # local build
```

## License

MIT — see [LICENSE](LICENSE).
