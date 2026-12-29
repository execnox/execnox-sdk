// Package client provides a retry-safe Go SDK for the Execnox Compute REST API.
package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPollInterval = 150 * time.Millisecond
	DefaultMaxRetries   = 3
	DefaultRetryBackoff = 200 * time.Millisecond
	DefaultOutputLimit  = 65536
)

// APIError represents a non-2xx HTTP error returned by the Node Agent.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("execnox API error (HTTP %d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("execnox API error (HTTP %d)", e.StatusCode)
}

func IsNotFound(err error) bool          { return hasStatus(err, http.StatusNotFound) }
func IsConflict(err error) bool          { return hasStatus(err, http.StatusConflict) }
func IsCapacityExhausted(err error) bool { return hasStatus(err, http.StatusTooManyRequests) }
func IsTooLarge(err error) bool          { return hasStatus(err, http.StatusRequestEntityTooLarge) }
func IsDiskFull(err error) bool          { return hasStatus(err, http.StatusInsufficientStorage) }

func hasStatus(err error, code int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == code
}

// Sandbox mirrors the REST representation of a Compute sandbox.
type Sandbox struct {
	ID                  string `json:"id"`
	OwnerID             string `json:"owner_id,omitempty"`
	SlotIndex           int    `json:"slot_index"`
	Status              string `json:"status"`
	Profile             string `json:"profile"`
	Image               string `json:"image,omitempty"`
	VCPU                int    `json:"vcpu"`
	MemMiB              int    `json:"mem_mib"`
	CreatedAt           string `json:"created_at"`
	ReadyAt             string `json:"ready_at,omitempty"`
	ExecutionDeadlineAt string `json:"execution_deadline_at"`
	HardDeadlineAt      string `json:"hard_deadline_at"`
	DeletedAt           string `json:"deleted_at,omitempty"`
	FailureReason       string `json:"failure_reason,omitempty"`
	StatusURL           string `json:"status_url"`
	Replayed            bool   `json:"replayed,omitempty"`
}

// Command mirrors the REST representation of an async command.
type Command struct {
	ID             string `json:"id"`
	SandboxID      string `json:"sandbox_id"`
	Status         string `json:"status"`
	ExitCode       *int   `json:"exit_code,omitempty"`
	Error          string `json:"error,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	StdoutBytes    int64  `json:"stdout_bytes"`
	StderrBytes    int64  `json:"stderr_bytes"`
	Truncated      bool   `json:"truncated"`
	CreatedAt      string `json:"created_at"`
	StartedAt      string `json:"started_at,omitempty"`
	FinishedAt     string `json:"finished_at,omitempty"`
	StatusURL      string `json:"status_url"`
	OutputURL      string `json:"output_url"`
	Replayed       bool   `json:"replayed,omitempty"`
}

// IsTerminal reports whether the command has finished executing.
func (c Command) IsTerminal() bool {
	return c.Status != "queued" && c.Status != "running"
}

// OutputChunk represents a single stdout/stderr chunk at a monotonic cursor offset.
type OutputChunk struct {
	Stream string `json:"stream"`
	Offset int64  `json:"offset"`
	Data   string `json:"data"`
}

// OutputPage is returned by GET /v1/sandboxes/{id}/commands/{cmd}/output.
type OutputPage struct {
	CommandID  string        `json:"command_id"`
	Status     string        `json:"status"`
	Cursor     int64         `json:"cursor"`
	NextCursor int64         `json:"next_cursor"`
	Chunks     []OutputChunk `json:"chunks"`
	EOF        bool          `json:"eof"`
	Truncated  bool          `json:"truncated"`
}

// FileUploadResult is returned by PUT /v1/sandboxes/{id}/files/{path}.
type FileUploadResult struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// ChargeBreakdown represents an offline pay-as-you-go cost estimate in exact micro-USD.
type ChargeBreakdown struct {
	ComputeVCPUMicroUSD int64  `json:"compute_vcpu_micro_usd"`
	ComputeRAMMicroUSD  int64  `json:"compute_ram_micro_usd"`
	StorageDiskMicroUSD int64  `json:"storage_disk_micro_usd"`
	TotalMicroUSD       int64  `json:"total_micro_usd"`
	TotalUSD            string `json:"total_usd"`
	InvoiceCentsUSD     int64  `json:"invoice_cents_usd"`
}

// UsageRecord represents a reconciled sandbox usage entry separating allocated vs measured use.
type UsageRecord struct {
	SandboxID                  string          `json:"sandbox_id"`
	Profile                    string          `json:"profile"`
	VCPU                       int             `json:"vcpu"`
	MemMiB                     int             `json:"mem_mib"`
	DiskGiB                    int             `json:"disk_gib"`
	Outcome                    string          `json:"outcome"`
	Reconciled                 bool            `json:"reconciled"`
	ProvisionAttemptSeconds    int64           `json:"provision_attempt_seconds"`
	AllocatedReadySeconds      int64           `json:"allocated_ready_seconds"`
	AllocatedExportOnlySeconds int64           `json:"allocated_export_only_seconds"`
	AllocatedTotalSeconds      int64           `json:"allocated_total_seconds"`
	HostOccupiedSeconds        int64           `json:"host_occupied_seconds"`
	CleanupDelaySeconds        int64           `json:"cleanup_delay_seconds"`
	CommandCount               int             `json:"command_count"`
	MeasuredCommandSeconds     int64           `json:"measured_command_seconds"`
	MeasuredOutputBytes        int64           `json:"measured_output_bytes"`
	MeasuredUploadBytes        int64           `json:"measured_upload_bytes"`
	MeasuredDownloadBytes      int64           `json:"measured_download_bytes"`
	EstimatedCharge            ChargeBreakdown `json:"estimated_charge"`
	ReconciledAt               string          `json:"reconciled_at"`
}

// UsageReport is returned by GET /v1/usage.
type UsageReport struct {
	OfflineEstimateOnly bool `json:"offline_estimate_only"`
	Summary             struct {
		SandboxCount           int    `json:"sandbox_count"`
		AllocatedTotalSeconds  int64  `json:"allocated_total_seconds"`
		MeasuredCommandSeconds int64  `json:"measured_command_seconds"`
		TotalMicroUSD          int64  `json:"total_micro_usd"`
		TotalUSD               string `json:"total_usd"`
		InvoiceCentsUSD        int64  `json:"invoice_cents_usd"`
	} `json:"summary"`
	Records []UsageRecord `json:"records"`
}

// CreateSandboxOptions configures CreateSandbox.
type CreateSandboxOptions struct {
	Profile        string
	Image          string
	IdempotencyKey string
}

// StartCommandOptions configures StartCommand.
type StartCommandOptions struct {
	Argv           []string
	Cwd            string
	TimeoutSeconds int
	IdempotencyKey string
}

// Option customizes a Client.
type Option func(*Client)

// WithHTTPClient sets a custom HTTP client.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.httpClient = hc
		}
	}
}

// WithRetry configures retry count and base backoff for transient failures on idempotent operations.
func WithRetry(maxRetries int, backoff time.Duration) Option {
	return func(c *Client) {
		if maxRetries >= 0 {
			c.maxRetries = maxRetries
		}
		if backoff > 0 {
			c.retryBackoff = backoff
		}
	}
}

// Client talks to an Execnox Compute Node Agent over HTTP.
type Client struct {
	baseURL      string
	token        string
	httpClient   *http.Client
	maxRetries   int
	retryBackoff time.Duration
}

// New creates a new Execnox Compute API client.
func New(baseURL, token string, opts ...Option) *Client {
	c := &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		httpClient: &http.Client{
			Timeout: 60 * time.Second,
		},
		maxRetries:   DefaultMaxRetries,
		retryBackoff: DefaultRetryBackoff,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// NewIdempotencyKey generates a random 32-char idempotency key with prefix.
func NewIdempotencyKey(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		prefix = "req"
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func isRetryableStatus(code int) bool {
	return code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, idemKey string, retryable bool, out any) (int, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		payload = b
	}

	attempts := 1
	if retryable {
		attempts += c.maxRetries
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			wait := c.retryBackoff * time.Duration(1<<(attempt-1))
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(wait):
			}
		}

		var bodyReader io.Reader
		if payload != nil {
			bodyReader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			continue
		}

		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(respBody)) > 0 {
				if err := json.Unmarshal(respBody, out); err != nil {
					return resp.StatusCode, fmt.Errorf("decode response: %w", err)
				}
			}
			return resp.StatusCode, nil
		}

		apiErr := decodeAPIError(resp.StatusCode, respBody)
		if retryable && isRetryableStatus(resp.StatusCode) {
			lastErr = apiErr
			continue
		}
		return resp.StatusCode, apiErr
	}
	return 0, lastErr
}

func decodeAPIError(status int, body []byte) *APIError {
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error != "" {
		return &APIError{StatusCode: status, Message: parsed.Error}
	}
	return &APIError{StatusCode: status, Message: strings.TrimSpace(string(body))}
}

// CreateSandbox submits an async sandbox creation request (202 Accepted).
// If IdempotencyKey is empty, one is generated so automatic retries stay idempotent.
func (c *Client) CreateSandbox(ctx context.Context, opts CreateSandboxOptions) (Sandbox, error) {
	idem := opts.IdempotencyKey
	if idem == "" {
		idem = NewIdempotencyKey("sb")
	}
	bodyMap := map[string]string{}
	if opts.Profile != "" {
		bodyMap["profile"] = opts.Profile
	}
	if opts.Image != "" {
		bodyMap["image"] = opts.Image
	}
	var body any
	if len(bodyMap) > 0 {
		body = bodyMap
	}
	var sb Sandbox
	_, err := c.doJSON(ctx, http.MethodPost, "/v1/sandboxes", body, idem, true, &sb)
	return sb, err
}

// GetSandbox fetches the current sandbox state.
func (c *Client) GetSandbox(ctx context.Context, sandboxID string) (Sandbox, error) {
	var sb Sandbox
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(sandboxID), nil, "", true, &sb)
	return sb, err
}

// WaitSandboxReady polls GetSandbox until the sandbox reaches "ready" or fails terminally.
func (c *Client) WaitSandboxReady(ctx context.Context, sandboxID string, poll time.Duration) (Sandbox, error) {
	if poll <= 0 {
		poll = DefaultPollInterval
	}
	for {
		sb, err := c.GetSandbox(ctx, sandboxID)
		if err != nil {
			return Sandbox{}, err
		}
		switch sb.Status {
		case "ready":
			return sb, nil
		case "export_only", "deleting", "deleted", "interrupted", "cleanup_failed":
			return sb, fmt.Errorf("sandbox %s entered %s (%s)", sb.ID, sb.Status, sb.FailureReason)
		}
		select {
		case <-ctx.Done():
			return Sandbox{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// DeleteSandbox deletes a sandbox (async 202/200, or synchronous 204 when sync=true).
func (c *Client) DeleteSandbox(ctx context.Context, sandboxID string, sync bool) (*Sandbox, error) {
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID)
	if sync {
		path += "?sync=true"
		_, err := c.doJSON(ctx, http.MethodDelete, path, nil, "", true, nil)
		return nil, err
	}
	var sb Sandbox
	_, err := c.doJSON(ctx, http.MethodDelete, path, nil, "", true, &sb)
	if err != nil {
		return nil, err
	}
	return &sb, nil
}

// StartCommand submits an async command execution request (202 Accepted).
// If IdempotencyKey is empty, one is generated so automatic retries stay idempotent.
func (c *Client) StartCommand(ctx context.Context, sandboxID string, opts StartCommandOptions) (Command, error) {
	if len(opts.Argv) == 0 || opts.Argv[0] == "" {
		return Command{}, errors.New("argv must be non-empty")
	}
	idem := opts.IdempotencyKey
	if idem == "" {
		idem = NewIdempotencyKey("cmd")
	}
	payload := map[string]any{
		"argv": opts.Argv,
	}
	if opts.Cwd != "" {
		payload["cwd"] = opts.Cwd
	}
	if opts.TimeoutSeconds > 0 {
		payload["timeout_seconds"] = opts.TimeoutSeconds
	}
	var cmd Command
	_, err := c.doJSON(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/commands", payload, idem, true, &cmd)
	return cmd, err
}

// GetCommand fetches the current status of a command.
func (c *Client) GetCommand(ctx context.Context, sandboxID, cmdID string) (Command, error) {
	var cmd Command
	path := fmt.Sprintf("/v1/sandboxes/%s/commands/%s", url.PathEscape(sandboxID), url.PathEscape(cmdID))
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, "", true, &cmd)
	return cmd, err
}

// ReadOutput reads bounded stdout/stderr chunks starting at cursor.
func (c *Client) ReadOutput(ctx context.Context, sandboxID, cmdID string, cursor int64, limit int) (OutputPage, error) {
	if limit <= 0 {
		limit = DefaultOutputLimit
	}
	var page OutputPage
	path := fmt.Sprintf("/v1/sandboxes/%s/commands/%s/output?cursor=%d&limit=%d",
		url.PathEscape(sandboxID), url.PathEscape(cmdID), cursor, limit)
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, "", true, &page)
	return page, err
}

// StreamOutput polls output from startCursor until EOF, writing stdout/stderr chunks to the provided writers,
// and returns the final command status and final next cursor.
func (c *Client) StreamOutput(
	ctx context.Context,
	sandboxID, cmdID string,
	startCursor int64,
	stdout, stderr io.Writer,
	poll time.Duration,
) (Command, int64, error) {
	if poll <= 0 {
		poll = DefaultPollInterval
	}
	cursor := startCursor
	for {
		page, err := c.ReadOutput(ctx, sandboxID, cmdID, cursor, DefaultOutputLimit)
		if err != nil {
			return Command{}, cursor, err
		}
		for _, ch := range page.Chunks {
			if ch.Stream == "stderr" {
				if stderr != nil {
					_, _ = io.WriteString(stderr, ch.Data)
				}
			} else {
				if stdout != nil {
					_, _ = io.WriteString(stdout, ch.Data)
				}
			}
		}
		cursor = page.NextCursor
		if page.EOF {
			cmd, err := c.GetCommand(ctx, sandboxID, cmdID)
			return cmd, cursor, err
		}
		if len(page.Chunks) == 0 {
			select {
			case <-ctx.Done():
				return Command{}, cursor, ctx.Err()
			case <-time.After(poll):
			}
		}
	}
}

func encodeRemoteFilePath(rel string) string {
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// UploadFile streams r into a workspace-relative file inside the sandbox.
// Set size to -1 if unknown; mode may be "", "0644", or "0755".
func (c *Client) UploadFile(ctx context.Context, sandboxID, remotePath string, r io.Reader, size int64, mode string) (FileUploadResult, error) {
	target := fmt.Sprintf("%s/v1/sandboxes/%s/files/%s", c.baseURL, url.PathEscape(sandboxID), encodeRemoteFilePath(remotePath))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, r)
	if err != nil {
		return FileUploadResult{}, err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	if mode != "" {
		req.Header.Set("X-Execnox-File-Mode", mode)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return FileUploadResult{}, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return FileUploadResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FileUploadResult{}, decodeAPIError(resp.StatusCode, body)
	}
	var res FileUploadResult
	if err := json.Unmarshal(body, &res); err != nil {
		return FileUploadResult{}, fmt.Errorf("decode upload response: %w", err)
	}
	return res, nil
}

// UploadLocalFile uploads a local regular file, preserving its executable bit (0755 vs 0644).
func (c *Client) UploadLocalFile(ctx context.Context, sandboxID, localPath, remotePath string) (FileUploadResult, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return FileUploadResult{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return FileUploadResult{}, err
	}
	if !info.Mode().IsRegular() {
		return FileUploadResult{}, fmt.Errorf("%s is not a regular file", localPath)
	}
	mode := "0644"
	if info.Mode().Perm()&0o100 != 0 {
		mode = "0755"
	}
	return c.UploadFile(ctx, sandboxID, remotePath, f, info.Size(), mode)
}

// DownloadFile streams a workspace file into w and returns bytes written.
func (c *Client) DownloadFile(ctx context.Context, sandboxID, remotePath string, w io.Writer) (int64, error) {
	target := fmt.Sprintf("%s/v1/sandboxes/%s/files/%s", c.baseURL, url.PathEscape(sandboxID), encodeRemoteFilePath(remotePath))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return 0, decodeAPIError(resp.StatusCode, body)
	}
	return io.Copy(w, resp.Body)
}

// DownloadLocalFile atomically downloads a workspace file to localPath.
func (c *Client) DownloadLocalFile(ctx context.Context, sandboxID, remotePath, localPath string) (int64, error) {
	dir := filepath.Dir(localPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".execnox-dl-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	n, err := c.DownloadFile(ctx, sandboxID, remotePath, tmp)
	closeErr := tmp.Close()
	if err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return 0, closeErr
	}
	if err := os.Rename(tmpPath, localPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	return n, nil
}

// GetSandboxUsage returns reconciled usage and offline cost estimate for a single sandbox.
func (c *Client) GetSandboxUsage(ctx context.Context, sandboxID string) (UsageRecord, error) {
	var rec UsageRecord
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/usage", nil, "", true, &rec)
	return rec, err
}

// ListUsage returns reconciled usage records and offline cost summary across sandboxes.
func (c *Client) ListUsage(ctx context.Context, limit int) (UsageReport, error) {
	path := "/v1/usage"
	if limit > 0 {
		path = fmt.Sprintf("/v1/usage?limit=%d", limit)
	}
	var rep UsageReport
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, "", true, &rep)
	return rep, err
}

// ParseContentLength helper kept private if needed later.
var _ = strconv.FormatInt
