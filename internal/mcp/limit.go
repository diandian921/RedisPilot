// Package mcp admits tool calls before the SDK dispatches them to Redis.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// One per identity, shared by all of its sessions. Fixed memory bound
// even when a caller supplies arbitrary target names.
type Limiter struct {
	mu      sync.Mutex
	end     time.Time
	used    int
	targets map[string]int
}

func (l *Limiter) Allow(now time.Time, name, tool string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.end) {
		l.end = now.Add(time.Minute)
		l.used = 0
		l.targets = map[string]int{}
	}
	cost := 1
	if tool == "scan" {
		cost = 5
	}
	if l.used+cost > 240 {
		return false
	}
	l.used += cost
	if name == "" {
		return true
	}
	if l.targets[name]+cost > 120 {
		return false
	}
	l.targets[name] += cost
	return true
}

type callKey struct{}
type admission struct {
	limiter *Limiter
	outcome string
}

// More charges every additional Redis operation at its original price.
// A standalone CLI invocation has no shared MCP quota.
func More(ctx context.Context, name, op string) bool {
	state, _ := ctx.Value(callKey{}).(*admission)
	return state == nil || state.limiter.Allow(time.Now(), name, op)
}

func Outcome(ctx context.Context, result string) {
	if state, ok := ctx.Value(callKey{}).(*admission); ok {
		state.outcome = result
	}
}

func (l *Limiter) Gate(identity string, audit io.Writer) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			call, ok := req.(*sdk.CallToolRequest)
			if !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			var target struct{ Name string }
			_ = json.Unmarshal(call.Params.Arguments, &target)
			op := call.Params.Name
			switch op {
			case "list_connections", "read", "inspect", "scan", "write", "delete", "change_access", "add_connection", "update_connection", "remove_connection":
			default:
				op = "unknown"
			}
			start := time.Now()
			allowed := l.Allow(start, target.Name, op)
			state := &admission{limiter: l, outcome: "denied"}
			if audit != nil {
				defer func() {
					fmt.Fprintf(audit, "%s client=%s tool=%s admitted=%t outcome=%s duration_ms=%d\n", start.UTC().Format(time.RFC3339), identity, op, allowed, state.outcome, time.Since(start).Milliseconds())
				}()
			}
			if !allowed {
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "tool rate limit exceeded; wait one minute"}}}, nil
			}
			state.outcome = "error"
			res, err := next(context.WithValue(ctx, callKey{}, state), method, req)
			if out, ok := res.(*sdk.CallToolResult); ok && err == nil && out != nil && !out.IsError {
				state.outcome = "success"
				if len(out.InputRequests) > 0 {
					state.outcome = "pending"
				}
			}
			return res, err
		}
	}
}
