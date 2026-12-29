package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSDKRetryIdempotencyAndEndpoints(t *testing.T) {
	var createCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			n := atomic.AddInt32(&createCalls, 1)
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":"transient"}`))
				return
			}
			if r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("missing Idempotency-Key")
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(Sandbox{ID: "0123456789abcdef0123456789abcdef", Status: "ready", Profile: "pilot"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes":
			_ = json.NewEncoder(w).Encode(SandboxListResponse{
				MaxSlots:  4,
				Sandboxes: []Sandbox{{ID: "0123456789abcdef0123456789abcdef", OwnerID: "team-a", SlotIndex: 0, Status: "ready"}},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/sandboxes/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "test-token")
	c.retryBackoff = 1

	sb, err := c.CreateSandbox(context.Background(), CreateSandboxOptions{Profile: "pilot"})
	if err != nil {
		t.Fatalf("CreateSandbox retry failed: %v", err)
	}
	if sb.ID != "0123456789abcdef0123456789abcdef" || atomic.LoadInt32(&createCalls) != 2 {
		t.Fatalf("unexpected retry result: sb=%+v calls=%d", sb, createCalls)
	}

	list, err := c.ListSandboxes(context.Background(), "", 10)
	if err != nil || list.MaxSlots != 4 || len(list.Sandboxes) != 1 {
		t.Fatalf("unexpected ListSandboxes: %+v err=%v", list, err)
	}

	if _, err := c.DeleteSandbox(context.Background(), sb.ID, true); err != nil {
		t.Fatalf("DeleteSandbox failed: %v", err)
	}
}
