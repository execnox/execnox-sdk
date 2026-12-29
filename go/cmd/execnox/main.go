// Command execnox is the developer CLI for the Execnox Compute REST API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/execnox/execnox-sdk/go/client"
)

const usageText = `Usage: execnox [global flags] <command> [args...]

Global flags (or env EXECNOX_API, EXECNOX_TOKEN, EXECNOX_TOKEN_FILE):
  --api <url>           Node Agent API base URL (default: http://127.0.0.1:17890)
  --token <token>       Bearer token (prefer EXECNOX_TOKEN or --token-file)
  --token-file <path>   Read bearer token from file
  --json                Emit JSON output for metadata commands

Commands:
  sandbox create [--profile pilot|lab-tiny] [--image <oci-ref>] [--idem-key <key>] [--wait]
  sandbox ls [--owner <owner-id>] [--limit <n>]
  sandbox get <sandbox-id>
  sandbox rm <sandbox-id> [--sync]
  exec <sandbox-id> [--cwd <dir>] [--timeout <sec>] [--idem-key <key>] [--detach] -- <argv...>
  logs <sandbox-id> <cmd-id> [--cursor <n>] [--follow]
  cp <local-path> <sandbox-id>:<remote-path>
  cp <sandbox-id>:<remote-path> <local-path>
  usage [--sandbox <sandbox-id>] [--limit <n>]
  key create --owner <owner-id> [--label <text>] [--role tenant|admin] [--max-concurrent <n>]
  key ls [--owner <owner-id>]
  key revoke <key-id>
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

type globalOpts struct {
	api       string
	token     string
	tokenFile string
	asJSON    bool
}

func resolveToken(g globalOpts) (string, error) {
	if t := strings.TrimSpace(g.token); t != "" {
		return t, nil
	}
	if p := strings.TrimSpace(g.tokenFile); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("read token file: %w", err)
		}
		tok := strings.TrimSpace(string(raw))
		if tok == "" {
			return "", errors.New("token file is empty")
		}
		return tok, nil
	}
	if t := strings.TrimSpace(os.Getenv("EXECNOX_TOKEN")); t != "" {
		return t, nil
	}
	if p := strings.TrimSpace(os.Getenv("EXECNOX_TOKEN_FILE")); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("read EXECNOX_TOKEN_FILE: %w", err)
		}
		tok := strings.TrimSpace(string(raw))
		if tok == "" {
			return "", errors.New("EXECNOX_TOKEN_FILE is empty")
		}
		return tok, nil
	}
	return "", errors.New("missing bearer token (set EXECNOX_TOKEN, EXECNOX_TOKEN_FILE, or --token-file)")
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("execnox", flag.ContinueOnError)
	fs.SetOutput(stderr)

	defaultAPI := strings.TrimSpace(os.Getenv("EXECNOX_API"))
	if defaultAPI == "" {
		defaultAPI = "http://127.0.0.1:17890"
	}

	var g globalOpts
	fs.StringVar(&g.api, "api", defaultAPI, "Node Agent API URL")
	fs.StringVar(&g.token, "token", "", "Bearer token")
	fs.StringVar(&g.tokenFile, "token-file", "", "Path to bearer token file")
	fs.BoolVar(&g.asJSON, "json", false, "Emit JSON output")
	fs.Usage = func() { fmt.Fprint(stderr, usageText) }

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(stderr, usageText)
		return 2
	}
	if rest[0] == "help" || rest[0] == "-h" || rest[0] == "--help" {
		fmt.Fprint(stdout, usageText)
		return 0
	}

	tok, err := resolveToken(g)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	c := client.New(g.api, tok)

	switch rest[0] {
	case "sandbox":
		return runSandbox(ctx, c, g, rest[1:], stdout, stderr)
	case "exec":
		return runExec(ctx, c, g, rest[1:], stdout, stderr)
	case "logs":
		return runLogs(ctx, c, g, rest[1:], stdout, stderr)
	case "cp":
		return runCopy(ctx, c, g, rest[1:], stdout, stderr)
	case "usage":
		return runUsage(ctx, c, g, rest[1:], stdout, stderr)
	case "key":
		return runKey(ctx, c, g, rest[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", rest[0], usageText)
		return 2
	}
}

func writeJSONOut(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func runSandbox(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: execnox sandbox <create|ls|get|rm> [flags]")
		return 2
	}
	switch args[0] {
	case "ls", "list":
		return runSandboxList(ctx, c, g, args[1:], stdout, stderr)
	case "create":
		fs := flag.NewFlagSet("sandbox create", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var profile, image, idem string
		var wait bool
		fs.StringVar(&profile, "profile", "pilot", "Sandbox profile (pilot or lab-tiny)")
		fs.StringVar(&image, "image", "", "Optional public OCI/Docker image (e.g. python:3.12-slim, alpine:3.20, ghcr.io/...)")
		fs.StringVar(&idem, "idem-key", "", "Idempotency-Key (auto-generated if omitted)")
		fs.BoolVar(&wait, "wait", false, "Wait until sandbox reaches ready")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		sb, err := c.CreateSandbox(ctx, client.CreateSandboxOptions{
			Profile:        profile,
			Image:          image,
			IdempotencyKey: idem,
		})
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if wait {
			sb, err = c.WaitSandboxReady(ctx, sb.ID, 150*time.Millisecond)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
		}
		if g.asJSON {
			writeJSONOut(stdout, sb)
		} else {
			fmt.Fprintln(stdout, sb.ID)
		}
		return 0

	case "get":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: execnox sandbox get <sandbox-id>")
			return 2
		}
		sb, err := c.GetSandbox(ctx, args[1])
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON {
			writeJSONOut(stdout, sb)
		} else {
			fmt.Fprintf(stdout, "id=%s status=%s profile=%s vcpu=%d mem_mib=%d exec_deadline=%s hard_deadline=%s\n",
				sb.ID, sb.Status, sb.Profile, sb.VCPU, sb.MemMiB, sb.ExecutionDeadlineAt, sb.HardDeadlineAt)
		}
		return 0

	case "rm", "delete":
		fs := flag.NewFlagSet("sandbox rm", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var syncDel bool
		fs.BoolVar(&syncDel, "sync", false, "Wait synchronously for teardown (HTTP 204)")
		// Allow flags before or after sandbox-id
		var sbID string
		var flagArgs []string
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "-") {
				flagArgs = append(flagArgs, a)
			} else if sbID == "" {
				sbID = a
			}
		}
		if err := fs.Parse(flagArgs); err != nil || sbID == "" {
			fmt.Fprintln(stderr, "usage: execnox sandbox rm <sandbox-id> [--sync]")
			return 2
		}
		sb, err := c.DeleteSandbox(ctx, sbID, syncDel)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON && sb != nil {
			writeJSONOut(stdout, sb)
		} else if !syncDel && sb != nil {
			fmt.Fprintf(stdout, "%s %s\n", sb.ID, sb.Status)
		}
		return 0

	default:
		fmt.Fprintf(stderr, "unknown sandbox subcommand %q\n", args[0])
		return 2
	}
}

func runExec(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, "usage: execnox exec <sandbox-id> [--cwd <dir>] [--timeout <sec>] [--idem-key <key>] [--detach] -- <argv...>")
		return 2
	}
	sbID := args[0]
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cwd, idem string
	var timeoutSec int
	var detach bool
	fs.StringVar(&cwd, "cwd", "", "Workspace-relative working directory")
	fs.IntVar(&timeoutSec, "timeout", 300, "Command timeout in seconds")
	fs.StringVar(&idem, "idem-key", "", "Idempotency-Key")
	fs.BoolVar(&detach, "detach", false, "Return command ID immediately without streaming output")

	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	argv := fs.Args()
	if len(argv) == 0 {
		fmt.Fprintln(stderr, "error: command argv required after flags (use -- before command flags)")
		return 2
	}

	cmd, err := c.StartCommand(ctx, sbID, client.StartCommandOptions{
		Argv:           argv,
		Cwd:            cwd,
		TimeoutSeconds: timeoutSec,
		IdempotencyKey: idem,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if detach {
		if g.asJSON {
			writeJSONOut(stdout, cmd)
		} else {
			fmt.Fprintln(stdout, cmd.ID)
		}
		return 0
	}

	finalCmd, _, err := c.StreamOutput(ctx, sbID, cmd.ID, 0, stdout, stderr, 100*time.Millisecond)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if finalCmd.Status == "timed_out" {
		fmt.Fprintf(stderr, "command %s timed out\n", finalCmd.ID)
		return 124
	}
	if finalCmd.Status != "exited" {
		fmt.Fprintf(stderr, "command %s ended with status %s (%s)\n", finalCmd.ID, finalCmd.Status, finalCmd.Error)
		return 1
	}
	if finalCmd.ExitCode != nil {
		return *finalCmd.ExitCode
	}
	return 0
}

func runLogs(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		fmt.Fprintln(stderr, "usage: execnox logs <sandbox-id> <cmd-id> [--cursor <n>] [--follow]")
		return 2
	}
	sbID := args[0]
	cmdID := args[1]

	fs := flag.NewFlagSet("logs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cursor int64
	var follow bool
	fs.Int64Var(&cursor, "cursor", 0, "Byte cursor offset to resume from")
	fs.BoolVar(&follow, "follow", false, "Stream output until command completes")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}

	if follow {
		finalCmd, _, err := c.StreamOutput(ctx, sbID, cmdID, cursor, stdout, stderr, 100*time.Millisecond)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if finalCmd.Status == "timed_out" {
			return 124
		}
		if finalCmd.Status != "exited" {
			fmt.Fprintf(stderr, "command %s ended with status %s\n", finalCmd.ID, finalCmd.Status)
			return 1
		}
		if finalCmd.ExitCode != nil {
			return *finalCmd.ExitCode
		}
		return 0
	}

	page, err := c.ReadOutput(ctx, sbID, cmdID, cursor, client.DefaultOutputLimit)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if g.asJSON {
		writeJSONOut(stdout, page)
		return 0
	}
	for _, ch := range page.Chunks {
		if ch.Stream == "stderr" {
			_, _ = io.WriteString(stderr, ch.Data)
		} else {
			_, _ = io.WriteString(stdout, ch.Data)
		}
	}
	return 0
}

func splitRemoteSpec(spec string) (sbID, remotePath string, ok bool) {
	idx := strings.IndexByte(spec, ':')
	if idx <= 0 || idx >= len(spec)-1 {
		return "", "", false
	}
	return spec[:idx], spec[idx+1:], true
}

func runCopy(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(stderr, "usage: execnox cp <local-path> <sandbox-id>:<remote-path>  OR  execnox cp <sandbox-id>:<remote-path> <local-path>")
		return 2
	}
	src, dst := args[0], args[1]
	srcSb, srcPath, srcIsRemote := splitRemoteSpec(src)
	dstSb, dstPath, dstIsRemote := splitRemoteSpec(dst)

	if srcIsRemote == dstIsRemote {
		fmt.Fprintln(stderr, "error: exactly one of source or destination must be <sandbox-id>:<remote-path>")
		return 2
	}

	if dstIsRemote {
		res, err := c.UploadLocalFile(ctx, dstSb, src, dstPath)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON {
			writeJSONOut(stdout, res)
		} else {
			fmt.Fprintf(stdout, "uploaded %s (%d bytes, sha256=%s)\n", res.Path, res.Size, res.SHA256)
		}
		return 0
	}

	n, err := c.DownloadLocalFile(ctx, srcSb, srcPath, dst)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if g.asJSON {
		writeJSONOut(stdout, map[string]any{"path": srcPath, "local_path": dst, "size": n})
	} else {
		fmt.Fprintf(stdout, "downloaded %s -> %s (%d bytes)\n", srcPath, dst, n)
	}
	return 0
}

func runUsage(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("usage", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var sbID string
	var limit int
	fs.StringVar(&sbID, "sandbox", "", "Inspect usage for a single sandbox ID")
	fs.IntVar(&limit, "limit", 50, "Maximum number of sandboxes to list")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if sbID != "" {
		rec, err := c.GetSandboxUsage(ctx, sbID)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON {
			writeJSONOut(stdout, rec)
		} else {
			fmt.Fprintf(stdout, "sandbox=%s outcome=%s alloc=%ds (ready=%ds export=%ds) measured_cmd=%ds cleanup_delay=%ds est=%s (offline model)\n",
				rec.SandboxID, rec.Outcome, rec.AllocatedTotalSeconds, rec.AllocatedReadySeconds,
				rec.AllocatedExportOnlySeconds, rec.MeasuredCommandSeconds, rec.CleanupDelaySeconds, rec.EstimatedCharge.TotalUSD)
		}
		return 0
	}
	rep, err := c.ListUsage(ctx, limit)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if g.asJSON {
		writeJSONOut(stdout, rep)
		return 0
	}
	fmt.Fprintf(stdout, "sandboxes=%d allocated=%ds measured_cmd=%ds estimated_total=%s (offline model only)\n",
		rep.Summary.SandboxCount, rep.Summary.AllocatedTotalSeconds, rep.Summary.MeasuredCommandSeconds, rep.Summary.TotalUSD)
	for _, r := range rep.Records {
		fmt.Fprintf(stdout, "  %s  %-19s  %-8s  alloc=%ds  cmd=%ds  delay=%ds  est=%s\n",
			r.SandboxID[:12], r.Outcome, r.Profile, r.AllocatedTotalSeconds, r.MeasuredCommandSeconds, r.CleanupDelaySeconds, r.EstimatedCharge.TotalUSD)
	}
	return 0
}
