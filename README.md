# Execnox CLI & SDK (Go & Python)

Official CLI and retry-safe client libraries for the **Execnox Compute** Firecracker microVM REST API (`https://api.execnox.ai`).

- **Hardware-isolated Firecracker microVMs** (`pilot`: 2 vCPU, 4 GiB RAM, 16 GiB workspace; 12 parallel microVMs booted in 2.07s)
- **Custom public Docker/OCI images** (`--image python:3.12-slim`, `alpine:3.20`, etc.) with pure-Go guest networking (no `iproute2` required)
- **Full dev toolchain + native Docker-in-Firecracker** in the default `pilot` image: Python 3.12 (`pip`, `venv`, `pytest`, `uv`), Node.js 22 (`npm`, `pnpm`), Go 1.24, `gcc`/`g++`/`make`, `git`, `ripgrep`, `jq`, `opencode`, `codex`, `claude`, `docker`, and `docker compose`
- **Zero external dependencies** in both Go (`go/client`) and Python 3.9+ (`python/execnox`)
- Automatic `Idempotency-Key` generation, safe retries on transient errors (`502`/`503`/`504`), cursor-resumable output streaming, bounded file upload/download, and reconciled usage tracking

[Website](https://execnox.ai) · [Live Benchmarks](https://execnox.ai/benchmarks) · [Lab Suite v2 (MIT)](https://github.com/execnox/lab-benchmarks) · [Request Closed Beta Access](https://execnox.ai/#waitlist)

---

## CLI Quickstart (Closed Beta)

1. Download the prebuilt static binary from [GitHub Releases](https://github.com/execnox/execnox-sdk/releases/latest) (or install via Go: `go install github.com/execnox/execnox-sdk/go/cmd/execnox@latest`):

```sh
# macOS (Apple Silicon)
curl -fsSL https://github.com/execnox/execnox-sdk/releases/latest/download/execnox-darwin-arm64 -o /usr/local/bin/execnox
chmod +x /usr/local/bin/execnox

# Linux (x86_64)
curl -fsSL https://github.com/execnox/execnox-sdk/releases/latest/download/execnox-linux-amd64 -o /usr/local/bin/execnox
chmod +x /usr/local/bin/execnox
```

2. Point the CLI at `https://api.execnox.ai` with your closed-beta `exk_*` API key:

```sh
export EXECNOX_API="https://api.execnox.ai"
export EXECNOX_TOKEN="exk_your_beta_key"
```

3. Boot an isolated Firecracker microVM (default toolchain + Docker, or any public OCI image), run commands, inspect usage, and tear it down:

```sh
# Default pilot image (includes native Docker Engine + Python/Node/Go + coding agents)
SB=$(execnox sandbox create --profile pilot --wait)
execnox exec "$SB" -- docker run --rm alpine:3.20 echo "hello from Docker inside Firecracker"
execnox sandbox rm "$SB" --sync

# Or boot any public Docker Hub / GHCR OCI image directly inside Firecracker
SB=$(execnox sandbox create --profile pilot --image python:3.12-slim --wait)
execnox exec "$SB" -- python3 --version
execnox usage "$SB"
execnox sandbox rm "$SB" --sync
```

---

## Python 3 Quickstart

```python
from execnox import ExecnoxClient

# Reads EXECNOX_API and EXECNOX_TOKEN (or EXECNOX_TOKEN_FILE)
client = ExecnoxClient.from_env()

sb = client.create_sandbox(profile="pilot", image="python:3.12-slim", wait=True)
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

sb, err := c.CreateSandbox(ctx, client.CreateSandboxOptions{
    Profile: "pilot",
    Image:   "python:3.12-slim",
})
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
