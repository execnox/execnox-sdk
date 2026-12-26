# Execnox CLI & SDK (Go & Python)

Official CLI and retry-safe client libraries for the **Execnox Compute** Firecracker microVM REST API (`https://api.execnox.ai`).

- **Hardware-isolated Firecracker microVMs** (`pilot`: 2 vCPU, 4 GiB RAM, 16 GiB workspace, sub-2s cold boot)
- **Full dev toolchain + native Docker Engine & Compose** inside every disposable microVM: Python 3.12 (`pip`, `venv`, `pytest`, `uv`), Node.js 22 (`npm`, `pnpm`), Go 1.24, `gcc`/`g++`/`make`, `git`, `ripgrep`, `jq`, `opencode`, `docker`, and `docker compose`
- **Zero external dependencies** in both Go (`go/client`) and Python 3.9+ (`python/execnox`)
- Automatic `Idempotency-Key` generation, safe retries on transient errors (`502`/`503`/`504`), cursor-resumable command output streaming, bounded file upload/download, and reconciled usage tracking

[Website](https://execnox.ai) · [Live Benchmarks](https://execnox.ai/benchmarks) · [Request Closed Beta Access](https://execnox.ai/#waitlist)

---

## CLI Quickstart (Closed Beta)

1. Download the prebuilt static binary for your platform from [GitHub Releases](https://github.com/execnox/execnox-sdk/releases/latest):

```sh
# macOS (Apple Silicon)
curl -fsSL https://github.com/execnox/execnox-sdk/releases/download/v0.10.0/execnox-v0.10.0-darwin-arm64 -o /usr/local/bin/execnox
chmod +x /usr/local/bin/execnox

# Linux (x86_64)
curl -fsSL https://github.com/execnox/execnox-sdk/releases/download/v0.10.0/execnox-v0.10.0-linux-amd64 -o /usr/local/bin/execnox
chmod +x /usr/local/bin/execnox
```

2. Point the CLI at `https://api.execnox.ai` with your closed-beta `exk_*` API key:

```sh
export EXECNOX_API="https://api.execnox.ai"
export EXECNOX_TOKEN="exk_your_beta_key"
```

3. Boot an isolated Firecracker microVM, run commands (including native `docker build` / `docker run`), inspect usage, and tear it down:

```sh
SB=$(execnox sandbox create --profile pilot --wait)
execnox exec "$SB" -- python3 --version
execnox exec "$SB" -- docker run --rm alpine:3.20 echo "hello from Docker inside Firecracker"
execnox usage "$SB"
execnox sandbox rm "$SB" --sync
```

---

## Python 3 Quickstart

```python
from execnox import ExecnoxClient

# Reads EXECNOX_API and EXECNOX_TOKEN (or EXECNOX_TOKEN_FILE)
client = ExecnoxClient.from_env()

sb = client.create_sandbox(profile="pilot", wait=True)
try:
    client.upload_file(sb.id, "hello.py", b"print('Hello from Firecracker!')\n")
    cmd = client.start_command(sb.id, ["python3", "hello.py"], timeout_seconds=60)
    final_cmd, next_cursor, stdout, stderr = client.stream_output(sb.id, cmd.id)
    print(stdout, "exit_code=", final_cmd.exit_code)
finally:
    client.delete_sandbox(sb.id, sync=True)
```

Run tests:
```sh
python3 -m unittest discover -s python/tests -v
```

---

## Go Quickstart

```go
c := client.New("https://api.execnox.ai", os.Getenv("EXECNOX_TOKEN"))

sb, err := c.CreateSandbox(ctx, client.CreateSandboxOptions{Profile: "pilot"})
if err != nil {
    log.Fatal(err)
}
sb, err = c.WaitSandboxReady(ctx, sb.ID, 0)
defer c.DeleteSandbox(ctx, sb.ID, true)

cmd, err := c.StartCommand(ctx, sb.ID, client.StartCommandOptions{
    Argv: []string{"python3", "--version"},
})
finalCmd, _, err := c.StreamOutput(ctx, sb.ID, cmd.ID, 0, os.Stdout, os.Stderr, 0)
```

Run tests:
```sh
cd go && go test -race -v ./...
```

---

## License

MIT — see [LICENSE](./LICENSE).
