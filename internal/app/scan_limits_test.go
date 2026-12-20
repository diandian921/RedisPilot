package app

import (
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
)

// gate:test wide-scan
func TestWideScan(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	huge := strings.Repeat("x", 70000)
	key := KeyInput{r.Name, "d:wide"}
	check(t, c.HSet(ctx, key.Key, "large", huge, "small", "kept").Err())
	check(t, c.SAdd(ctx, "d:set", huge, "kept").Err())
	check(t, c.Set(ctx, "d:"+huge, "ignored", 0).Err())
	page, err := p.read(ctx, Read{KeyInput: key})
	check(t, err)
	if page.Skipped != 1 || len(page.Entries) != 1 || page.Entries[0].Value != "kept" {
		t.Fatal("lost valid hash entry")
	}
	out, err := p.readTool(ctx, readOptions{Read: Read{KeyInput: key}, FieldsOnly: true})
	check(t, err)
	slices.Sort(out.Fields)
	if !slices.Equal(out.Fields, []string{"large", "small"}) || len(out.Entries) != 0 {
		t.Fatal("lost names")
	}
	out, err = p.read(ctx, Read{KeyInput: KeyInput{r.Name, "d:set"}})
	check(t, err)
	if out.Skipped != 1 || len(out.Items) != 1 || out.Items[0].Value != "kept" {
		t.Fatal("lost set member")
	}
	out, err = p.scan(ctx, Scan{Name: r.Name, Prefix: "d:"})
	check(t, err)
	if out.Skipped != 1 || !slices.Contains(out.Keys, key.Key) {
		t.Fatal("lost key")
	}
	check(t, c.HSet(ctx, key.Key, "huge", strings.Repeat("z", 1<<20)).Err())
	if _, err = p.read(ctx, Read{KeyInput: key}); !errors.Is(err, errBudget) {
		t.Fatal(err)
	}
}

// gate:test field-pages
func TestFieldPages(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	q := readOptions{Read: Read{KeyInput: KeyInput{r.Name, "d:h"}, Field: "v"}, FieldPages: true}
	for _, s := range []string{"", strings.Repeat("汉", 24000), strings.Repeat("\xff", 128<<10)} {
		check(t, c.HSet(ctx, q.Key, q.Field, s).Err())
		var got strings.Builder
		for i := 0; ; i++ {
			if i > 70 {
				t.Fatal("cursor loop")
			}
			out, e := p.readPage(ctx, q)
			check(t, e)
			if len(out.Entries) != 1 || len(out.Mask(true).Entries) != 0 {
				t.Fatal("missing or leaked field")
			}
			entry := out.Entries[0]
			if entry.Base64 {
				b, err := base64.StdEncoding.DecodeString(entry.Value)
				check(t, err)
				got.Write(b)
			} else {
				got.WriteString(entry.Value)
			}
			q.Cursor = out.Cursor
			if !out.Truncated {
				break
			}
			if i == 0 {
				if _, e = p.read(ctx, q.Read); !errors.Is(e, errCursor) {
					t.Fatal(e)
				}
				check(t, c.HSet(ctx, q.Key, q.Field, "changed").Err())
			}
		}
		if got.String() != s {
			t.Fatal("corrupt field")
		}
	}
	check(t, c.HSet(ctx, q.Key, q.Field, strings.Repeat("a", (128<<10)+1)).Err())
	if _, e := p.readPage(ctx, q); e == nil {
		t.Fatal("oversize")
	}
	q.Field = "absent"
	out, e := p.readPage(ctx, q)
	check(t, e)
	if len(out.Entries) > 0 {
		t.Fatal("absent")
	}
	q.Field = ""
	if _, e = p.readPage(ctx, q); e == nil {
		t.Fatal("missing field")
	}
}
