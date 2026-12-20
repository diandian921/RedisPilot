package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/admission"
)

func releaseLab(t *testing.T) (string, *redis.Client) {
	dir := filepath.Join(t.TempDir(), "state")
	addr := fixture(t, "")
	c := seed(t, addr, 1, "")
	check(t, run(t.Context(), []string{"-dir", dir, "add", "-name", "lab", "-db", "1", "-prefix", "d:", "-address", addr, "-auth", "none", "-read-only"}))
	return dir, c
}

// gate:test field-and-strict
func TestFieldAndStrict(t *testing.T) {
	ctx := t.Context()
	dir, c := releaseLab(t)
	check(t, c.HSet(ctx, "d:h", "tier", "silver", "lang", "").Err())
	s := session(t, dir, false)
	for _, v := range []any{"", nil} {
		if call(ctx, s, "read", map[string]any{"name": "lab", "key": "d:h", "field": v}, &Page{}) == nil {
			t.Fatal("invalid field expanded selection")
		}
	}
	for _, tc := range []struct {
		field string
		count int
	}{{"", 2}, {"lang", 1}, {"tier", 1}, {"missing", 0}} {
		var out Page
		check(t, call(ctx, s, "read", Read{KeyInput: KeyInput{"lab", "d:h"}, Field: tc.field}, &out))
		if len(out.Entries) != tc.count || tc.field == "lang" && out.Entries[0].Value != "" {
			t.Fatal(out)
		}
	}
	cli := func(args ...string) error { return run(ctx, append([]string{"-dir", dir}, args...)) }
	for _, op := range []string{"write", "read"} {
		if err := cli(op, "-name", "lab", "-key", "d:h", "-field", ""); err == nil || !strings.Contains(err.Error(), "nonempty") {
			t.Fatal(op, err)
		}
	}
	check(t, c.Set(ctx, "d:b", strings.Repeat("x", 4097), 0).Err())
	if e := cli("read", "-name", "lab", "-key", "d:b", "-strict"); e == nil || !strings.Contains(e.Error(), "truncated") {
		t.Fatal(e)
	}
	check(t, cli("read", "-name", "lab", "-key", "d:b", "-strict", "-pages", "3"))
}

// gate:test sparse-scan
func TestSparseScan(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	pipe := c.Pipeline()
	for i := range 8192 {
		pipe.Set(ctx, fmt.Sprint("other:", i), 1, 0)
	}
	for i := range 3 {
		pipe.Set(ctx, fmt.Sprint("d:x", i), 1, 0)
	}
	_, err := pipe.Exec(ctx)
	check(t, err)
	in := Scan{r.Name, "d:x", ""}
	found := map[string]bool{}
	for i := 0; ; i++ {
		if i >= 64 {
			t.Fatal("excessive empty pages")
		}
		out, e := p.scan(ctx, in)
		check(t, e)
		for _, k := range out.Keys {
			if !strings.HasPrefix(k, in.Prefix) {
				t.Fatal(k)
			}
			found[k] = true
		}
		if !out.Truncated {
			t.Log("pages", i+1)
			break
		}
		if out.Cursor == "" {
			t.Fatal("lost cursor")
		}
		in.Cursor = out.Cursor
	}
	if len(found) != 3 {
		t.Fatal(found)
	}
}

// gate:test doctor
func TestDoctor(t *testing.T) {
	dir, c := releaseLab(t)
	cli := func(args ...string) error { return run(t.Context(), append([]string{"-dir", dir, "doctor"}, args...)) }
	check(t, cli("-all"))
	check(t, cli("-name", "lab"))
	if cli("-all", "-name", "lab") == nil || cli("-name", "missing") == nil || cli("-all=false") == nil || cli("-clients", "missing") == nil {
		t.Fatal("invalid doctor flags")
	}
	file := filepath.Join(t.TempDir(), "clients")
	now := time.Now()
	check(t, os.WriteFile(file, []byte("a reader "+tokenA+" "+now.Add(time.Hour).UTC().Format(time.RFC3339)+"\nb reader "+tokenB+"\n"), 0600))
	check(t, cli("-clients", file))
	if grantHealth(file, now.Add(time.Hour)) == nil {
		t.Fatal("expired")
	}
	check(t, c.Do(t.Context(), "acl", "setuser", "default", "-ping").Err())
	if cli("-all") == nil {
		t.Fatal("denied PING reported healthy")
	}
	if classify(errors.New("ERR DB index is out of range")) != errDB {
		t.Fatal("db")
	}
}

// gate:test audit-outcome
func TestAuditOutcome(t *testing.T) {
	var l admission.Limiter
	var log bytes.Buffer
	for _, tc := range []struct {
		err     error
		outcome string
	}{{nil, "success"}, {errUnknown, "unknown"}, {errTimeout, "timeout"}, {errACL, "denied"}, {errRedis, "error"}, {errDisconnect, "disconnected"}, {errResponse, "server"}, {errBudget, "budget"}} {
		log.Reset()
		h := l.Gate("client", &log, admission.Tools{"read": {}})(func(ctx context.Context, _ string, _ mcp.Request) (mcp.Result, error) {
			recordOutcome(ctx, tc.err)
			admission.Target(ctx, "lab")
			admission.Target(ctx, "lab")
			if !admission.More(ctx, "lab", "scan") {
				t.Fatal("quota")
			}
			return &mcp.CallToolResult{IsError: tc.err != nil}, nil
		})
		_, _ = h(t.Context(), "tools/call", &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "read", Arguments: json.RawMessage(`{"name":"lab","key":"private"}`)}})
		var event struct {
			Outcome, Client, Tool string
			Targets               []string
			Duration              *int64 `json:"duration_ms"`
		}
		if json.Unmarshal(log.Bytes(), &event) != nil || event.Client != "client" || event.Tool != "read" || event.Outcome != tc.outcome || event.Duration == nil || strings.Join(event.Targets, ",") != "lab" || strings.Contains(log.String(), "private") {
			t.Fatal(log.String())
		}
	}
}
