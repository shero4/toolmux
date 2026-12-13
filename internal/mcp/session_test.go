package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shero4/toolmux/internal/store"
)

// legacyUpstream speaks the session-based legacy handshake. Each initialize
// issues a new session; the first session is forgotten before tools/call.
func legacyUpstream(t *testing.T, onCall func(w http.ResponseWriter, id int64)) (*httptest.Server, *atomic.Int32) {
	var sessions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var request rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case "server/discover":
			writeTestError(t, w, request.ID, -32601, "method not found")
		case "initialize":
			n := sessions.Add(1)
			w.Header().Set("Mcp-Session-Id", "session-"+string(rune('0'+n)))
			writeTestResult(t, w, request.ID, map[string]any{"protocolVersion": legacyProtocol, "capabilities": map[string]any{}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call", "tools/list":
			if r.Header.Get("Mcp-Session-Id") == "session-1" {
				http.Error(w, "session not found", http.StatusNotFound)
				return
			}
			if request.Method == "tools/list" {
				writeTestResult(t, w, request.ID, map[string]any{"tools": []any{}})
				return
			}
			onCall(w, request.ID)
		}
	}))
	return server, &sessions
}

func TestExpiredUpstreamSessionIsReinitializedOnceAndRetried(t *testing.T) {
	server, sessions := legacyUpstream(t, func(w http.ResponseWriter, id int64) {
		writeTestResult(t, w, id, map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})
	})
	defer server.Close()
	result, err := NewClient().Call(context.Background(), store.Connection{EndpointURL: server.URL}, store.Credential{}, "balance", store.ToolCall{Arguments: json.RawMessage(`{}`)}, json.RawMessage(`{"type":"object"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(result) || sessions.Load() != 2 {
		t.Fatalf("result %s after %d sessions", result, sessions.Load())
	}
}

func TestExpiredUpstreamSessionDuringDiscoveryIsRetried(t *testing.T) {
	server, sessions := legacyUpstream(t, nil)
	defer server.Close()
	if _, err := NewClient().Discover(context.Background(), store.Connection{EndpointURL: server.URL}, store.Credential{}); err != nil {
		t.Fatal(err)
	}
	if sessions.Load() != 2 {
		t.Fatalf("sessions = %d, want 2", sessions.Load())
	}
}

func TestUpstreamUnknownToolErrorIsRecognized(t *testing.T) {
	server, _ := legacyUpstream(t, func(w http.ResponseWriter, id int64) {
		writeTestError(t, w, id, -32602, "Unknown tool: balance")
	})
	defer server.Close()
	_, err := NewClient().Call(context.Background(), store.Connection{EndpointURL: server.URL}, store.Credential{}, "balance", store.ToolCall{Arguments: json.RawMessage(`{}`)}, json.RawMessage(`{"type":"object"}`))
	if !errors.Is(err, ErrUnknownTool) {
		t.Fatalf("got %v, want ErrUnknownTool", err)
	}
}

func TestUpstream503IsNotReportedAsUnauthorized(t *testing.T) {
	previous := retrySleep
	retrySleep = func(context.Context, time.Duration) error { return nil }
	defer func() { retrySleep = previous }()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "debugger disabled", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	_, err := NewClient().Discover(context.Background(), store.Connection{EndpointURL: server.URL}, store.Credential{})
	if err == nil || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("got %v, want a non-authorization error", err)
	}
}

func TestUnknownToolResultDetection(t *testing.T) {
	cases := []struct {
		result string
		want   bool
	}{
		{`{"isError":true,"structuredContent":{"error":"unknown_tool"}}`, true},
		{`{"isError":true,"content":[{"type":"text","text":"Unknown tool: get_x"}]}`, true},
		{`{"isError":true,"structuredContent":{"error":"forbidden"}}`, false},
		{`{"content":[{"type":"text","text":"Unknown tool: but not an error"}]}`, false},
	}
	for _, tc := range cases {
		var decoded map[string]any
		_ = json.Unmarshal([]byte(tc.result), &decoded)
		if got := unknownToolResult(decoded); got != tc.want {
			t.Errorf("%s: got %v", tc.result, got)
		}
	}
}

type recordingRefresher struct {
	mu  sync.Mutex
	ids []string
}

func (r *recordingRefresher) CheckMany(ids []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ids = append(r.ids, ids...)
}

func TestCatalogRefreshIsThrottledPerConnection(t *testing.T) {
	refresher := &recordingRefresher{}
	handler := NewHandler(nil, nil, nil, nil)
	handler.refreshCatalog("a") // no refresher: no-op
	handler.SetCatalogRefresher(refresher)
	handler.refreshCatalog("a")
	handler.refreshCatalog("a")
	handler.refreshCatalog("b")
	if len(refresher.ids) != 2 || refresher.ids[0] != "a" || refresher.ids[1] != "b" {
		t.Fatalf("refreshed %v", refresher.ids)
	}
}

func TestCatalogVersionChangesWithDefinitions(t *testing.T) {
	tools := []store.Tool{{ExposedName: "a__x", Description: "x", InputSchema: json.RawMessage(`{"type":"object"}`)}}
	first := catalogVersion(tools)
	if first != catalogVersion(tools) || len(first) != 16 {
		t.Fatalf("unstable version %q", first)
	}
	tools[0].Description = "changed"
	if catalogVersion(tools) == first {
		t.Fatal("version did not change with the description")
	}
}
