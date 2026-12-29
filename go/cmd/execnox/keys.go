package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/execnox/execnox-sdk/go/client"
)

func runSandboxList(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sandbox ls", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var ownerID string
	var limit int
	fs.StringVar(&ownerID, "owner", "", "Filter by owner_id (admin only)")
	fs.IntVar(&limit, "limit", 50, "Maximum sandboxes to display")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	resp, err := c.ListSandboxes(ctx, ownerID, limit)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if g.asJSON {
		writeJSONOut(stdout, resp)
		return 0
	}
	fmt.Fprintf(stdout, "max_slots=%d count=%d\n", resp.MaxSlots, len(resp.Sandboxes))
	for _, sb := range resp.Sandboxes {
		imgPart := ""
		if sb.Image != "" {
			imgPart = "  image=" + sb.Image
		}
		fmt.Fprintf(stdout, "%s  owner=%s  slot=%d  status=%s  profile=%s%s\n",
			sb.ID, sb.OwnerID, sb.SlotIndex, sb.Status, sb.Profile, imgPart)
	}
	return 0
}

func runKey(ctx context.Context, c *client.Client, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: execnox key <create|ls|revoke> [flags]")
		return 2
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("key create", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var ownerID, label, role string
		var maxConc, maxTTL, dailySec int
		fs.StringVar(&ownerID, "owner", "", "Owner/tenant ID (e.g. team-acme)")
		fs.StringVar(&label, "label", "", "Human-readable key label")
		fs.StringVar(&role, "role", "tenant", "Role: tenant or admin")
		fs.IntVar(&maxConc, "max-concurrent", 0, "Per-tenant max concurrent sandboxes (0 = node limit)")
		fs.IntVar(&maxTTL, "max-ttl", 0, "Per-sandbox max execution TTL in seconds (0 = node default)")
		fs.IntVar(&dailySec, "daily-seconds", 0, "Per-tenant UTC daily sandbox seconds quota (0 = unlimited)")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if ownerID == "" {
			fmt.Fprintln(stderr, "error: --owner is required")
			return 2
		}
		resp, err := c.CreateAPIKey(ctx, client.CreateAPIKeyRequest{
			OwnerID:                ownerID,
			Label:                  label,
			Role:                   role,
			MaxConcurrentSandboxes: maxConc,
			MaxSandboxTTLSeconds:   maxTTL,
			DailySandboxSeconds:    dailySec,
		})
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON {
			writeJSONOut(stdout, resp)
		} else {
			fmt.Fprintf(stdout, "id=%s owner=%s role=%s prefix=%s max_concurrent=%d max_ttl=%ds daily=%ds\napi_key=%s\n",
				resp.Key.ID, resp.Key.OwnerID, resp.Key.Role, resp.Key.KeyPrefix,
				resp.Key.MaxConcurrentSandboxes, resp.Key.MaxSandboxTTLSeconds, resp.Key.DailySandboxSeconds, resp.APIKey)
		}
		return 0

	case "ls", "list":
		fs := flag.NewFlagSet("key ls", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var ownerID string
		fs.StringVar(&ownerID, "owner", "", "Optional owner_id filter")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		keys, err := c.ListAPIKeys(ctx, ownerID)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON {
			writeJSONOut(stdout, map[string]any{"keys": keys})
			return 0
		}
		for _, k := range keys {
			state := "active"
			if k.RevokedAt != "" {
				state = "revoked"
			}
			fmt.Fprintf(stdout, "%s  owner=%s  role=%s  prefix=%s  max_concurrent=%d  max_ttl=%ds  daily=%ds  state=%s  label=%s\n",
				k.ID, k.OwnerID, k.Role, k.KeyPrefix, k.MaxConcurrentSandboxes, k.MaxSandboxTTLSeconds, k.DailySandboxSeconds, state, k.Label)
		}
		return 0

	case "revoke":
		if len(args) < 2 {
			fmt.Fprintln(stderr, "usage: execnox key revoke <key-id>")
			return 2
		}
		k, err := c.RevokeAPIKey(ctx, args[1])
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if g.asJSON {
			writeJSONOut(stdout, k)
		} else {
			fmt.Fprintf(stdout, "revoked id=%s owner=%s at=%s\n", k.ID, k.OwnerID, k.RevokedAt)
		}
		return 0

	default:
		fmt.Fprintf(stderr, "unknown key subcommand %q\n", args[0])
		return 2
	}
}
