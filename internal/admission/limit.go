// Package admission admits tool calls before the SDK dispatches them to Redis.
// gate:file limit
package admission

import (
	"context"
	"encoding/json"
	"io"
	"slices"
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
	mu      sync.Mutex
	targets []string
}

// More charges every additional Redis operation at its original price.
// A standalone CLI invocation has no shared MCP quota.
func More(ctx context.Context, name, op string) bool {
	state, _ := ctx.Value(callKey{}).(*admission)
	return state == nil || state.limiter.Allow(time.Now(), name, op)
}

// Target records only a validated, authorized connection alias. Request
// arguments, Redis keys and values must never enter the audit stream.
func Target(ctx context.Context, name string) {
	state, _ := ctx.Value(callKey{}).(*admission)
	if state == nil {
		return
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if len(state.targets) < 16 && !slices.Contains(state.targets, name) {
		state.targets = append(state.targets, name)
	}
}

func Outcome(ctx context.Context, result string) {
	if state, ok := ctx.Value(callKey{}).(*admission); ok {
		state.outcome = result
	}
}

// Tools is built with the server before dispatch starts. Only names
// registered for that view may reach the audit log.
type Tools map[string]struct{}

func (l *Limiter) Gate(identity string, audit io.Writer, tools Tools) sdk.Middleware {
	return func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			call, ok := req.(*sdk.CallToolRequest)
			if !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			var target struct{ Name string }
			_ = json.Unmarshal(call.Params.Arguments, &target)
			op := call.Params.Name
			if _, known := tools[op]; !known {
				op = "unknown"
			}
			start := time.Now()
			allowed := l.Allow(start, target.Name, op)
			state := &admission{limiter: l, outcome: "denied"}
			if audit != nil {
				defer func() {
					slices.Sort(state.targets)
					_ = json.NewEncoder(audit).Encode(map[string]any{
						"at": start.UTC().Format(time.RFC3339Nano), "client": identity, "tool": op, "admitted": allowed,
						"outcome": state.outcome, "duration_ms": time.Since(start).Milliseconds(), "targets": state.targets,
					})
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
