package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/policy"
)

// gate:test collections
func TestCollections(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	for i := range 35 {
		v := fmt.Sprintf("v%02d", i)
		check(t, c.RPush(ctx, "d:list", v).Err())
		check(t, c.SAdd(ctx, "d:set", v).Err())
		check(t, c.ZAdd(ctx, "d:zset", redis.Z{Score: float64(i), Member: v}).Err())
		check(t, c.Do(ctx, "XADD", "d:stream", "*", "x", v, "x", "\xff").Err())
	}
	for _, kind := range []string{"list", "set", "zset", "stream"} {
		t.Run(kind, func(t *testing.T) {
			key := KeyInput{r.Name, "d:" + kind}
			m, e := p.inspect(ctx, key)
			check(t, e)
			if m.Length == nil || *m.Length != 35 || m.Type != kind {
				t.Fatal(m)
			}
			if _, e = p.read(ctx, Read{KeyInput: key, Field: "x"}); !errors.Is(e, errFieldType) {
				t.Fatal(e)
			}
			in := Read{KeyInput: key}
			seen := map[string]bool{}
			for i := 0; ; i++ {
				if i >= 40 {
					t.Fatal("cursor did not converge")
				}
				out, err := p.read(ctx, in)
				check(t, err)
				if kind == "stream" {
					if out.StreamID == "" || len(out.Entries) != 2 || out.Entries[0].Field != "x" || out.Entries[1].Field != "x" || !out.Entries[1].Base64 {
						t.Fatal(out)
					}
					seen[out.Entries[0].Value] = true
				} else {
					if len(out.Items) > 16 {
						t.Fatal(out)
					}
					for _, item := range out.Items {
						if kind != "set" && item.Value != fmt.Sprintf("v%02d", len(seen)) {
							t.Fatal(item)
						}
						if kind == "zset" && item.Score != fmt.Sprint(len(seen)) {
							t.Fatal(item)
						}
						seen[item.Value] = true
					}
				}
				if !out.Truncated {
					break
				}
				in.Cursor = out.Cursor
				if in.Cursor == "" {
					t.Fatal("no continuation")
				}
				if _, err = p.read(ctx, Read{KeyInput: KeyInput{r.Name, "d:missing"}, Cursor: out.Cursor}); !errors.Is(err, errCursor) {
					t.Fatal(err)
				}
			}
			if len(seen) != 35 {
				t.Fatal(seen)
			}
		})
	}
	check(t, c.RPush(ctx, "d:b", strings.Repeat("a", chunk), "\xff", strings.Repeat("b", chunk+1)).Err())
	in := Read{KeyInput: KeyInput{r.Name, "d:b"}}
	for i := range 2 {
		page, e := p.read(ctx, in)
		check(t, e)
		if len(page.Items) != 1 || page.Truncated != (i == 0) || page.Items[0].Base64 != (i == 1) || page.Skipped != i {
			t.Fatal("chunk or binary", page.Skipped)
		}
		in.Cursor = page.Cursor
	}
	check(t, c.Do(ctx, "XADD", "d:big", "*", "x", strings.Repeat("s", chunk)).Err())
	if out, e := p.read(ctx, Read{KeyInput: KeyInput{r.Name, "d:big"}}); e != nil || out.Skipped != 1 || out.Truncated || len(out.Entries) != 0 {
		t.Fatal(e)
	}
}

// gate:test compare-and-redact
func TestCompareAndRedact(t *testing.T) {
	ctx := t.Context()
	dir, c := releaseLab(t)
	other := seed(t, c.Options().Addr, 2, "")
	check(t, run(ctx, []string{"-dir", dir, "add", "-name", "two", "-db", "2", "-prefix", "d:", "-address", c.Options().Addr, "-auth", "none", "-read-only"}))
	check(t, c.HSet(ctx, "d:sensitive", "sensitive", "sensitive").Err())
	check(t, other.Set(ctx, "d:sensitive", "other", time.Minute).Err())
	s := session(t, dir, false)
	a, b := KeyInput{"lab", "d:sensitive"}, KeyInput{"two", "d:sensitive"}
	in := Inspect{a, []KeyInput{b, {"lab", "d:missing"}}}
	var m Page
	check(t, call(ctx, s, "inspect", in, &m))
	if m.Type != "hash" || len(m.Also) != 2 || m.Also[0].Type != "string" || *m.Also[0].TTL <= 0 || m.Also[1].Type != "none" {
		t.Fatal(m)
	}
	for _, op := range []string{"read", "scan"} {
		input := map[string]any{"name": "lab", "redact": true}
		if op == "scan" {
			input["prefix"] = "d:"
		} else {
			input["key"] = "d:sensitive"
		}
		var out Page
		check(t, call(ctx, s, op, input, &out))
		data, _ := json.Marshal(out)
		if strings.Contains(string(data), "sensitive") || out.RedactedCount == nil || *out.RedactedCount != 1 {
			t.Fatal(string(data))
		}
	}
	for _, args := range [][]string{{"list", "-redact"}, {"read", "-redact", "-name", "lab", "-key", a.Key}, {"scan", "-redact", "-name", "lab", "-prefix", "d:"}, {"inspect", "-name", "lab", "-key", a.Key, "-also", "two=" + b.Key}} {
		data, e := process(dir, args...).Output()
		check(t, e)
		if strings.Contains(string(data), "sensitive") || strings.Contains(string(data), "lab") {
			t.Fatal(string(data))
		}
	}
	check(t, c.RPush(ctx, "d:l", "\xff").Err())
	var out Page
	check(t, call(ctx, s, "read", KeyInput{"lab", "d:l"}, &out))
	if len(out.Items) != 1 || !out.Items[0].Base64 {
		t.Fatal(out)
	}
}

// gate:test batch-access
func TestBatchAccess(t *testing.T) {
	p, _, r, _ := lab(t)
	ctx := t.Context()
	first := KeyInput{r.Name, "d:x"}
	b, e := p.create(ctx, newRecord(Connection{Name: "other", Address: r.Address, DB: 2, Prefix: "d:", Auth: "none"}, ""), "", false)
	check(t, e)
	p.grants = policy.Scope{r.ID: policy.Inspect}
	for _, bad := range [][]KeyInput{{{b.Name, "d:x"}}, {{r.Name, "outside"}}, {{"", ""}}, make([]KeyInput, 16)} {
		if out, e := p.compare(ctx, Inspect{first, bad}); e == nil || out.Type != "" || len(out.Also) != 0 {
			t.Fatal("partial or out-of-scope result", out, e)
		}
	}
	if _, e := p.readTool(ctx, readOptions{Read: Read{KeyInput: first}, Redact: true}); !errors.Is(e, errMissing) {
		t.Fatal(e)
	}
}

// gate:test collection-boundaries
func TestCollectionBoundaries(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	check(t, c.RPush(ctx, "d:list", "v").Err())
	check(t, c.SAdd(ctx, "d:set", "v").Err())
	check(t, c.ZAdd(ctx, "d:zset", redis.Z{Member: "v"}).Err())
	check(t, c.Do(ctx, "XADD", "d:stream", "*", "x", "y").Err())
	for _, tc := range []struct{ kind, size, read string }{{"list", "llen", "lrange"}, {"set", "scard", "sscan"}, {"zset", "zcard", "zrange"}, {"stream", "xlen", "xrange"}} {
		t.Run(tc.kind, func(t *testing.T) {
			key := KeyInput{r.Name, "d:" + tc.kind}
			check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-"+tc.size, "-"+tc.read).Err())
			m, err := p.inspect(ctx, key)
			check(t, err)
			if m.Length != nil || m.Type != tc.kind || m.TTL == nil {
				t.Fatal(m)
			}
			data, e := p.read(ctx, Read{KeyInput: key})
			if !errors.Is(e, errACL) || len(data.Items)+len(data.Entries) != 0 {
				t.Fatal(data, e)
			}
			check(t, c.Do(ctx, "ACL", "SETUSER", "default", "+"+tc.size, "+"+tc.read).Err())
			check(t, c.Del(ctx, key.Key).Err())
			out, e := p.collection(ctx, c, key.Key, position{cursorBinding: cursorBinding{kind: tc.kind}})
			check(t, e)
			if out.Type != "none" {
				t.Fatal("expired", out)
			}
		})
	}
	args := []any{"XADD", "d:wide", "*"}
	for range 17 {
		args = append(args, "x", "y")
	}
	check(t, c.Do(ctx, args...).Err())
	if out, e := p.read(ctx, Read{KeyInput: KeyInput{r.Name, "d:wide"}}); e != nil || out.Skipped != 1 || out.Truncated || len(out.Entries) != 0 {
		t.Fatal(e)
	}
	text := "sensitive"
	redacted := Page{Value: &text}.Mask(true)
	if redacted.Value != nil || redacted.RedactedCount == nil || *redacted.RedactedCount != 1 {
		t.Fatal(redacted)
	}
}

// gate:test batch-quota
func TestBatchQuota(t *testing.T) {
	dir, _ := releaseLab(t)
	s := session(t, dir, false)
	key := KeyInput{"lab", "d:x"}
	input := Inspect{KeyInput: key}
	for range 15 {
		input.Also = append(input.Also, key)
	}
	for range 7 {
		check(t, call(t.Context(), s, "inspect", input, &Page{}))
	}
	if e := call(t.Context(), s, "inspect", input, &Page{}); e == nil || !strings.Contains(e.Error(), "rate limit") {
		t.Fatal(e)
	}
}
