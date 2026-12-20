package app

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

// gate:test text-boundaries
func TestTextBoundaries(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	for _, char := range []string{"é", "汉", "🌍", "\xff\x80"} {
		for n := 1; n < len(char); n++ {
			value := strings.Repeat("a", chunk-n) + char + strings.Repeat("中", 1500)
			check(t, c.Set(ctx, "d:text", value, 0).Err())
			in := Read{KeyInput: KeyInput{r.Name, "d:text"}}
			var all string
			for i := 0; ; i++ {
				out, err := p.read(ctx, in)
				check(t, err)
				if i > 5 || out.Value == nil {
					t.Fatal("no progress")
				}
				part := *out.Value
				if out.Base64 {
					if char != "\xff\x80" {
						t.Fatalf("split %q at %d", char, n)
					}
					b, e := base64.StdEncoding.DecodeString(part)
					check(t, e)
					part = string(b)
				}
				if len(part) > chunk || len(part) == 0 {
					t.Fatal("chunk size")
				}
				all += part
				if !out.Truncated {
					break
				}
				in.Cursor = out.Cursor
			}
			if all != value {
				t.Fatal("lost or duplicated bytes")
			}
		}
	}
}

// gate:test mixed-pages
func TestMixedPages(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	big := strings.Repeat("b", chunk+1)
	huge := strings.Repeat("x", 66000)
	check(t, c.HSet(ctx, "d:h", "ok", "small", "big", big, "\xff", "invalid").Err())
	check(t, c.RPush(ctx, "d:l", "a", big, "b").Err())
	check(t, c.SAdd(ctx, "d:s", "a", big, "b").Err())
	check(t, c.ZAdd(ctx, "d:z", redis.Z{Member: "a"}, redis.Z{Member: big, Score: 1}, redis.Z{Member: "b", Score: 2}).Err())
	check(t, c.RPush(ctx, "d:hl", "a", huge, "b").Err())
	check(t, c.ZAdd(ctx, "d:hz", redis.Z{Member: "a"}, redis.Z{Member: huge, Score: 1}, redis.Z{Member: "b", Score: 2}).Err())
	for _, k := range []string{"a", "\xff", strings.Repeat("k", 513), "b"} {
		check(t, c.Set(ctx, "d:scan:"+k, "v", 0).Err())
	}
	for _, key := range []string{"h", "l", "s", "z", "hl", "hz", "scan"} {
		t.Run(key, func(t *testing.T) {
			var got []string
			skipped := 0
			in := Read{KeyInput: KeyInput{r.Name, "d:" + key}}
			for i := 0; ; i++ {
				if i > 8 {
					t.Fatal("stuck")
				}
				var page Page
				var err error
				if key == "scan" {
					page, err = p.scan(ctx, Scan{r.Name, "d:scan:", in.Cursor})
				} else {
					page, err = p.read(ctx, in)
				}
				check(t, err)
				skipped += page.Skipped
				for _, item := range page.Items {
					got = append(got, item.Value)
				}
				for _, item := range page.Entries {
					got = append(got, item.Field+"="+item.Value)
				}
				for _, k := range page.Keys {
					got = append(got, strings.TrimPrefix(k, "d:scan:"))
				}
				if page.Truncated != (page.Cursor != "") {
					t.Fatal("missing cursor")
				}
				if !page.Truncated {
					break
				}
				in.Cursor = page.Cursor
			}
			if key == "scan" || key == "s" {
				slices.Sort(got)
			}
			want := []string{"a", "b"}
			omit := 1
			if key == "scan" || key == "h" {
				omit = 2
			}
			if key == "h" {
				want = []string{"ok=small"}
			}
			if skipped != omit || !slices.Equal(got, want) {
				t.Fatalf("got %d items and %d skipped", len(got), skipped)
			}
		})
	}
}

// gate:test stream-recovery
func TestStreamRecovery(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	for i, v := range []string{"before", strings.Repeat("x", 66000), "middle", strings.Repeat("x", 2049), "after"} {
		check(t, c.Do(ctx, "XADD", "d:x", fmt.Sprintf("%d-0", i+1), "f", v).Err())
	}
	in := Read{KeyInput: KeyInput{r.Name, "d:x"}}
	var ids []string
	skipped := 0
	for i := 0; ; i++ {
		if i > 6 {
			t.Fatal("stuck")
		}
		out, e := p.read(ctx, in)
		check(t, e)
		skipped += out.Skipped
		if out.StreamID != "" {
			ids = append(ids, out.StreamID)
		}
		if !out.Truncated {
			break
		}
		in.Cursor = out.Cursor
	}
	if !slices.Equal(ids, []string{"1-0", "3-0", "5-0"}) || skipped != 2 {
		t.Fatal(ids, skipped)
	}
}

// gate:test read-modes
func TestReadModes(t *testing.T) {
	ctx := t.Context()
	dir, c := releaseLab(t)
	check(t, c.HSet(ctx, "d:h", "big", strings.Repeat("x", 2049), "ok", "small").Err())
	for i := range 4 {
		check(t, c.Do(ctx, "XADD", "d:x", fmt.Sprintf("%d-0", i+1), "f", "one", "f", "\xff").Err())
	}
	s := session(t, dir, false)
	read := func(k string, opts map[string]any) (Page, error) {
		opts["name"] = "lab"
		opts["key"] = "d:" + k
		var out Page
		err := call(ctx, s, "read", opts, &out)
		return out, err
	}
	h, e := read("h", map[string]any{"fields_only": true})
	check(t, e)
	slices.Sort(h.Fields)
	if !slices.Equal(h.Fields, []string{"big", "ok"}) || len(h.Entries) > 0 || h.Skipped != 0 {
		t.Fatal(h)
	}
	masked, e := read("h", map[string]any{"redact": true})
	check(t, e)
	if masked.RedactedCount == nil || *masked.RedactedCount != 1 || masked.Skipped != 1 || len(masked.Entries) != 0 {
		t.Fatal(masked)
	}
	for _, bad := range []map[string]any{{"fields_only": true, "field": "ok"}, {"stream_count": 1}, {"stream_count": 0}, {"field": "big"}} {
		if _, e = read("h", bad); e == nil {
			t.Fatal("invalid", bad)
		}
	}
	x, e := read("x", map[string]any{"stream_count": 3})
	check(t, e)
	if len(x.Records) != 3 || x.Records[2].StreamID != "3-0" || len(x.Records[0].Entries) != 2 || !x.Records[0].Entries[1].Base64 || x.Cursor == "" {
		t.Fatal(x)
	}
	for _, bad := range []map[string]any{{"cursor": x.Cursor}, {"stream_count": 17}, {"fields_only": true}} {
		if _, e = read("x", bad); e == nil {
			t.Fatal("invalid", bad)
		}
	}
	last, e := read("x", map[string]any{"cursor": x.Cursor, "stream_count": 3})
	check(t, e)
	if len(last.Records) != 1 || last.Records[0].StreamID != "4-0" || last.Truncated {
		t.Fatal(last)
	}
	masked, e = read("x", map[string]any{"redact": true, "stream_count": 2})
	check(t, e)
	if masked.RedactedCount == nil || *masked.RedactedCount != 2 || len(masked.Records) != 0 {
		t.Fatal(masked)
	}
	cli := func(key string, args ...string) error {
		return run(ctx, append([]string{"-dir", dir, "read", "-name", "lab", "-key", "d:" + key, "-strict", "-pages", "3"}, args...))
	}
	check(t, cli("h", "-fields-only"))
	check(t, cli("x", "-stream-count", "2"))
	if e = cli("h", "-redact"); e == nil || !strings.Contains(e.Error(), "skipped") {
		t.Fatal(e)
	}
	check(t, c.RPush(ctx, "d:l", strings.Repeat("x", 2049), strings.Repeat("v", 2048), "end").Err())
	if e = cli("l", "-redact"); e == nil || !strings.Contains(e.Error(), "skipped") {
		t.Fatal(e)
	}
}

// gate:test registry-capacity
func TestRegistryCapacity(t *testing.T) {
	p, _, r, _ := lab(t)
	ctx := t.Context()
	// A failed SQL write is neither a duplicate nor a quota rejection.
	// The next insert must still be able to acquire the writer.
	_, err := p.db.ExecContext(ctx, `CREATE TEMP TRIGGER reject_insert BEFORE INSERT ON connections
 BEGIN SELECT RAISE(ABORT, 'test write blocked'); END`)
	check(t, err)
	r.Name = "denied"
	if e := p.db.insert(ctx, newRecord(r, ""), false); e == nil || !strings.Contains(e.Error(), "test write blocked") || errors.Is(e, errConflict) || errors.Is(e, errCapacity) {
		t.Fatal("masked storage error", e)
	}
	_, err = p.db.ExecContext(ctx, "DROP TRIGGER reject_insert")
	check(t, err)
	for i := 1; i <= 32; i++ {
		r.Name = fmt.Sprintf("test%d", i)
		e := p.db.insert(ctx, newRecord(r, ""), i%2 == 0)
		if i == 32 {
			if !errors.Is(e, errCapacity) {
				t.Fatal(e)
			}
		} else {
			check(t, e)
		}
	}
	r.Name = "lab"
	if e := p.db.insert(ctx, newRecord(r, ""), false); !errors.Is(e, errConflict) {
		t.Fatal(e)
	}
	check(t, p.db.DB.Close())
	if e := p.db.insert(ctx, newRecord(r, ""), false); e == nil {
		t.Fatal("masked closed registry")
	}
}

// gate:test read-page-limits
func TestReadPageLimits(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	for i := range 18 {
		check(t, c.HSet(ctx, "d:many", fmt.Sprintf("f%02d", i)+strings.Repeat("n", 400), "secret").Err())
		check(t, c.Do(ctx, "XADD", "d:batch", "*", "f", "x", "f", "y").Err())
	}
	in := readOptions{Read: Read{KeyInput: KeyInput{r.Name, "d:many"}}, FieldsOnly: true}
	fields := map[string]bool{}
	for i := 0; ; i++ {
		if i > 16 {
			t.Fatal("stuck")
		}
		out, err := p.readTool(ctx, in)
		check(t, err)
		if len(out.Entries) > 0 || len(strings.Join(out.Fields, "")) > chunk || len(out.Mask(true).Fields) > 0 {
			t.Fatal("fields leaked or exceeded budget")
		}
		for _, field := range out.Fields {
			fields[field] = true
		}
		if !out.Truncated {
			break
		}
		in.Cursor = out.Cursor
		if _, err = p.read(ctx, in.Read); !errors.Is(err, errCursor) {
			t.Fatal("mode changed", err)
		}
	}
	if len(fields) != 18 {
		t.Fatal(len(fields))
	}
	in = readOptions{Read: Read{KeyInput: KeyInput{r.Name, "d:batch"}}, StreamCount: 16}
	for _, n := range []int{8, 8, 2} {
		out, e := p.readTool(ctx, in)
		check(t, e)
		if len(out.Records) != n || out.Truncated != (n == 8) {
			t.Fatal(n, len(out.Records))
		}
		in.Cursor = out.Cursor
	}
	for range 2 {
		check(t, c.Do(ctx, "XADD", "d:bytes", "*", "f", strings.Repeat("v", 1024)).Err())
	}
	in.Key = "d:bytes"
	out, e := p.readTool(ctx, in)
	check(t, e)
	if len(out.Records) != 1 || !out.Truncated || out.Skipped != 0 {
		t.Fatal("wrong byte cutoff")
	}
	in.Key = "other:bytes"
	if _, e = p.readTool(ctx, in); !errors.Is(e, errPrefix) {
		t.Fatal(e)
	}
	check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-hscan").Err())
	if _, e = p.readTool(ctx, readOptions{Read: Read{KeyInput: KeyInput{r.Name, "d:many"}}, FieldsOnly: true}); !errors.Is(e, errACL) {
		t.Fatal(e)
	}
	var pos position
	check(t, resumeStream(&pos, "-", 1, ^uint64(0)))
	if !slices.Equal(pos.pending, []string{"2-0"}) {
		t.Fatal(pos.pending)
	}
	check(t, resumeStream(&pos, "-", ^uint64(0), ^uint64(0)))
	if len(pos.pending) != 0 || resumeStream(&pos, "9-1", 9, 0) == nil {
		t.Fatal("invalid continuation")
	}
	// Even an all-skipped page must lead to the remaining valid item.
	for range 16 {
		check(t, c.RPush(ctx, "d:manybad", strings.Repeat("x", chunk+1)).Err())
	}
	check(t, c.RPush(ctx, "d:manybad", "tail").Err())
	q := Read{KeyInput: KeyInput{r.Name, "d:manybad"}}
	page, e := p.read(ctx, q)
	check(t, e)
	if page.Skipped != 16 || !page.Truncated || len(page.Items) > 0 {
		t.Fatal(page)
	}
	q.Cursor = page.Cursor
	page, e = p.read(ctx, q)
	check(t, e)
	if page.Truncated || len(page.Items) != 1 || page.Items[0].Value != "tail" {
		t.Fatal(page)
	}
}
