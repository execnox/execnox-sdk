# Execnox SDK (Go & Python)

Official retry-safe client libraries for the **Execnox Compute** Firecracker microVM REST API.

- **Zero external dependencies** in both Go (`go/client`) and Python 3.9+ (`python/execnox`)
- Automatic `Idempotency-Key` generation and safe retries on transient errors (`502`/`503`/`504`)
- Cursor-resumable command output streaming across disconnects and node restarts
- Bounded workspace file upload/download, reconciled usage inspection, and per-tenant API key management

[Website](https://execnox.ai) · [Live Benchmarks](https://execnox.ai/benchmarks) · [Request Closed Beta Access](https://execnox.ai/#waitlist)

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
