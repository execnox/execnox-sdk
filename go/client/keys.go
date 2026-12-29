package client

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// SandboxListResponse is returned by GET /v1/sandboxes.
type SandboxListResponse struct {
	MaxSlots  int       `json:"max_slots"`
	Sandboxes []Sandbox `json:"sandboxes"`
}

// APIKey mirrors the REST metadata for a per-tenant or admin API key (never includes secret hash).
type APIKey struct {
	ID                     string `json:"id"`
	OwnerID                string `json:"owner_id"`
	Label                  string `json:"label"`
	Role                   string `json:"role"`
	KeyPrefix              string `json:"key_prefix"`
	MaxConcurrentSandboxes int    `json:"max_concurrent_sandboxes"`
	MaxSandboxTTLSeconds   int    `json:"max_sandbox_ttl_seconds,omitempty"`
	DailySandboxSeconds    int    `json:"daily_sandbox_seconds,omitempty"`
	CreatedAt              string `json:"created_at"`
	RevokedAt              string `json:"revoked_at,omitempty"`
	LastUsedAt             string `json:"last_used_at,omitempty"`
}

// CreateAPIKeyRequest configures a new API key created by an admin.
type CreateAPIKeyRequest struct {
	OwnerID                string `json:"owner_id"`
	Label                  string `json:"label,omitempty"`
	Role                   string `json:"role,omitempty"`
	MaxConcurrentSandboxes int    `json:"max_concurrent_sandboxes,omitempty"`
	MaxSandboxTTLSeconds   int    `json:"max_sandbox_ttl_seconds,omitempty"`
	DailySandboxSeconds    int    `json:"daily_sandbox_seconds,omitempty"`
}

// CreateAPIKeyResponse returns the key metadata and one-time raw API secret.
type CreateAPIKeyResponse struct {
	Key    APIKey `json:"key"`
	APIKey string `json:"api_key"`
}

// ListSandboxes returns sandboxes visible to the authenticated principal.
func (c *Client) ListSandboxes(ctx context.Context, ownerID string, limit int) (SandboxListResponse, error) {
	q := url.Values{}
	if ownerID != "" {
		q.Set("owner_id", ownerID)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	path := "/v1/sandboxes"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out SandboxListResponse
	if _, err := c.doJSON(ctx, http.MethodGet, path, nil, "", true, &out); err != nil {
		return SandboxListResponse{}, err
	}
	return out, nil
}

// CreateAPIKey provisions a new per-tenant or admin API key (requires admin privileges).
func (c *Client) CreateAPIKey(ctx context.Context, req CreateAPIKeyRequest) (CreateAPIKeyResponse, error) {
	var out CreateAPIKeyResponse
	if _, err := c.doJSON(ctx, http.MethodPost, "/v1/admin/keys", req, "", false, &out); err != nil {
		return CreateAPIKeyResponse{}, err
	}
	return out, nil
}

// ListAPIKeys lists API key metadata (requires admin privileges).
func (c *Client) ListAPIKeys(ctx context.Context, ownerID string) ([]APIKey, error) {
	path := "/v1/admin/keys"
	if ownerID != "" {
		path += "?owner_id=" + url.QueryEscape(ownerID)
	}
	var out struct {
		Keys []APIKey `json:"keys"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, path, nil, "", true, &out); err != nil {
		return nil, err
	}
	return out.Keys, nil
}

// RevokeAPIKey immediately revokes an API key by ID (requires admin privileges).
func (c *Client) RevokeAPIKey(ctx context.Context, keyID string) (APIKey, error) {
	var out struct {
		Key APIKey `json:"key"`
	}
	if _, err := c.doJSON(ctx, http.MethodDelete, "/v1/admin/keys/"+url.PathEscape(keyID), nil, "", true, &out); err != nil {
		return APIKey{}, err
	}
	return out.Key, nil
}
