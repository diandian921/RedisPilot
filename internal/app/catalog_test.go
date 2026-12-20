package app

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/diandian921/RedisPilot/internal/admission"
	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// gate:test registered-tools
func TestRegisteredTools(t *testing.T) {
	cat := toolCatalog{server: mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil), names: admission.Tools{}}
	tool(cat, "future_lookup", "example", true, false, func(context.Context, KeyInput) (Page, error) { return Page{}, nil })
	restrictedTool(cat, "future_mutation", "example", func(context.Context, Delete, confirm) (MutationResult, error) { return MutationResult{}, nil })
	var buf bytes.Buffer
	var limiter admission.Limiter
	h := limiter.Gate("reader", &buf, cat.names)(func(context.Context, string, mcp.Request) (mcp.Result, error) { return &mcp.CallToolResult{}, nil })
	for name, want := range map[string]string{"future_lookup": "future_lookup", "future_mutation": "future_mutation", "read": "unknown", "not-in-catalog": "unknown"} {
		buf.Reset()
		_, e := h(t.Context(), "tools/call", &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: name}})
		check(t, e)
		var event struct{ Tool string }
		check(t, json.Unmarshal(buf.Bytes(), &event))
		if event.Tool != want {
			t.Fatal(name, event.Tool)
		}
	}
}

// gate:test typed-actions
func TestTypedActions(t *testing.T) {
	var allows func(policy.Scope, string, policy.Action) bool = policy.Scope.Allows
	for _, grants := range []policy.Scope{nil, {}, {"id": policy.Scan}, {"id": "typo"}} {
		for _, op := range []policy.Action{"unknown", policy.Delete, policy.Set, policy.HSet} {
			if allows(grants, "id", op) {
				t.Fatal("non-read operation admitted")
			}
		}
	}
	if len((policy.Scope{"id": "typo"}).Operations("id")) != 0 {
		t.Fatal("invalid grant admits inspect")
	}
}
