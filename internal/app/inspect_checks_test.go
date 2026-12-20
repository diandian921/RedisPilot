package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/diandian921/RedisPilot/internal/diagnosis"
	"github.com/diandian921/RedisPilot/internal/policy"
)

// gate:test cache-checks
func TestCacheChecks(t *testing.T) {
	ctx := t.Context()
	dir, c := releaseLab(t)
	second := seed(t, c.Options().Addr, 2, "")
	check(t, run(ctx, []string{"-dir", dir, "add", "-name", "other", "-db", "2", "-prefix", "d:", "-address", c.Options().Addr, "-auth", "none", "-read-only"}))
	check(t, c.Set(ctx, "d:one", `{"sample":"not-returned"}`, time.Minute).Err())
	check(t, second.Set(ctx, "d:one", "not-returned", 0).Err())
	check(t, c.HSet(ctx, "d:hash", "f", "v").Err())
	check(t, c.Set(ctx, "d:big", strings.Repeat(" ", chunk)+"1", 0).Err())
	check(t, c.Set(ctx, "d:binary", "\xff", 0).Err())
	check(t, c.Set(ctx, "d:empty", "", 0).Err())
	s := session(t, dir, false)
	args := map[string]any{"name": "lab", "key": "d:one", "checks": map[string]any{"expected_type": "string", "min_ttl_ms": 0, "max_ttl_ms": 70000, "encoding": "json"},
		"also": []KeyInput{{"other", "d:one"}, {"lab", "d:missing"}, {"lab", "d:hash"}, {"lab", "d:big"}, {"lab", "d:binary"}, {"lab", "d:empty"}}}
	var out Page
	check(t, call(ctx, s, "inspect", args, &out))
	want := []diagnosis.Finding{
		{Type: "match", TTL: "in_range", Encoding: "valid"},
		{Type: "match", TTL: "persistent", Encoding: "invalid"},
		{Type: "missing", TTL: "missing", Encoding: "missing"},
		{Type: "mismatch", TTL: "persistent", Encoding: "not_string"},
		{Type: "match", TTL: "persistent", Encoding: "too_large"},
		{Type: "match", TTL: "persistent", Encoding: "invalid"},
		{Type: "match", TTL: "persistent", Encoding: "invalid"},
	}
	if len(out.Findings) != len(want) || len(out.Also) != len(want)-1 {
		t.Fatal(out)
	}
	for i, f := range out.Findings {
		if f != want[i] {
			t.Fatal(i, f)
		}
	}
	b, e := json.Marshal(out)
	check(t, e)
	for _, secret := range []string{"not-returned", "d:one", "other", "sample"} {
		if strings.Contains(string(b), secret) {
			t.Fatal("leaked", string(b))
		}
	}
	cli := func(args ...string) error {
		return run(ctx, append([]string{"-dir", dir, "inspect", "-name", "lab", "-key", "d:one"}, args...))
	}
	check(t, cli("-also", "other=d:one", "-encoding", "json", "-expect-type", "string", "-min-ttl-ms", "0", "-max-ttl-ms", "80000"))
	for _, bad := range [][]string{{"-encoding", "pickle"}, {"-expect-type", "opaque"}, {"-min-ttl-ms", "-1"}, {"-min-ttl-ms", "4", "-max-ttl-ms", "2"}, {"-max-ttl-ms", "invalid"}, {"-encoding", "json", "-expect-type", "list"}} {
		if cli(bad...) == nil {
			t.Fatal("invalid check", bad)
		}
	}
	for _, bad := range []map[string]any{{"encoding": "xml"}, {"min_ttl_ms": -1}, {"unexpected": true}} {
		args["checks"] = bad
		if call(ctx, s, "inspect", args, &Page{}) == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// gate:test diagnostic-grants
func TestDiagnosticGrants(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	check(t, c.Set(ctx, "d:v", "sample", time.Minute).Err())
	other, e := p.create(ctx, newRecord(Connection{Name: "other", Address: r.Address, Prefix: "d:", DB: 2, Auth: "none"}, ""), "", false)
	check(t, e)
	grants := policy.Scope{r.ID: policy.Inspect, other.ID: policy.Inspect}
	v := p.sharedState.session("reader", policy.Reader, grants, deployment{})
	target := KeyInput{"lab", "d:v"}
	in := inspectOptions{Inspect: Inspect{KeyInput: target}, Checks: diagnosis.Checks{ExpectedType: "string"}}
	out, e := v.inspectTool(ctx, in)
	check(t, e)
	if len(out.Findings) != 1 || out.Findings[0].Type != "match" {
		t.Fatal(out)
	}
	in.Checks.Encoding = "utf8"
	if _, e = v.inspectTool(ctx, in); !errors.Is(e, errMissing) {
		t.Fatal(e)
	}
	grants[r.ID] = policy.Read
	in.Also = []KeyInput{{"other", "d:v"}}
	if out, e = v.inspectTool(ctx, in); !errors.Is(e, errMissing) || len(out.Findings) > 0 || out.Type != "" {
		t.Fatal("partial", out, e)
	}
	in.Also = nil
	check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-getrange").Err())
	if _, e = v.inspectTool(ctx, in); !errors.Is(e, errACL) {
		t.Fatal(e)
	}
	in.Checks.Encoding = ""
	if _, e = v.inspectTool(ctx, in); e != nil {
		t.Fatal(e)
	}
	in.Key = "other:v"
	if _, e = v.inspectTool(ctx, in); !errors.Is(e, errPrefix) {
		t.Fatal(e)
	}
}
