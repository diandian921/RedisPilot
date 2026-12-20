package app

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

// gate:test read-denials
func TestReadDenials(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	str := KeyInput{r.Name, "d:string"}
	hash := KeyInput{r.Name, "d:hash"}
	check(t, c.Set(ctx, str.Key, "value", time.Minute).Err())
	check(t, c.HSet(ctx, hash.Key, "field", "value").Err())
	for _, tc := range []struct {
		command string
		request func() (Page, error)
	}{
		{"scan", func() (Page, error) { return p.scan(ctx, Scan{Name: r.Name, Prefix: "d:"}) }},
		{"type", func() (Page, error) { return p.inspect(ctx, str) }},
		{"pttl", func() (Page, error) { return p.inspect(ctx, str) }},
		{"strlen", func() (Page, error) { return p.inspect(ctx, str) }},
		{"hstrlen", func() (Page, error) { return p.read(ctx, Read{KeyInput: hash, Field: "field"}) }},
		{"hget", func() (Page, error) { return p.read(ctx, Read{KeyInput: hash, Field: "field"}) }},
		{"hscan", func() (Page, error) { return p.read(ctx, Read{KeyInput: hash}) }},
	} {
		t.Run(tc.command, func(t *testing.T) {
			if _, err := tc.request(); err != nil {
				t.Fatal("positive control", err)
			}
			check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-"+tc.command).Err())
			out, err := tc.request()
			check(t, c.Do(ctx, "ACL", "SETUSER", "default", "+"+tc.command).Err())
			if !errors.Is(err, errACL) || out.Value != nil || len(out.Keys)+len(out.Entries) > 0 {
				t.Fatal("denial lost or data returned", err)
			}
		})
	}
}

// gate:test read-encoding-and-limits
func TestReadEncodingAndLimits(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	key := KeyInput{r.Name, "d:bytes"}
	check(t, c.Set(ctx, key.Key, "\xff\x00", time.Minute).Err())
	out, err := p.read(ctx, Read{KeyInput: key})
	check(t, err)
	if !out.Base64 || out.Value == nil || *out.Value != base64.StdEncoding.EncodeToString([]byte{255, 0}) {
		t.Fatal("binary value changed")
	}
	if _, err = p.read(ctx, Read{KeyInput: key, Field: "a"}); err == nil || !strings.Contains(err.Error(), "Hash") {
		t.Fatal(err)
	}
	if _, err = p.read(ctx, Read{KeyInput: key, Field: strings.Repeat("x", 513)}); !errors.Is(err, errFieldName) {
		t.Fatal(err)
	}
	list := KeyInput{r.Name, "d:list"}
	check(t, c.LPush(ctx, list.Key, "one").Err())
	info, err := p.inspect(ctx, list)
	check(t, err)
	if info.Type != "list" || info.Length == nil || *info.Length != 1 {
		t.Fatal(info)
	}
	if page, err := p.read(ctx, Read{KeyInput: list}); err != nil || len(page.Items) != 1 || page.Items[0].Value != "one" {
		t.Fatal(err)
	}
	big := KeyInput{r.Name, "d:hash"}
	check(t, c.HSet(ctx, big.Key, "big", strings.Repeat("z", chunk+1)).Err())
	if _, err = p.read(ctx, Read{KeyInput: big, Field: "big"}); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatal(err)
	}
	if page, err := p.read(ctx, Read{KeyInput: big}); err != nil || page.Skipped != 1 || page.Truncated || len(page.Entries) != 0 {
		t.Fatal(err)
	}
	cursor := p.pages.finish(Page{}, position{cursorBinding: cursorBinding{revision: r.Revision, kind: "scan", key: "d:"}, pending: []string{"outside"}})
	if _, err = p.scan(ctx, Scan{r.Name, "d:", cursor.Cursor}); !errors.Is(err, errPrefix) {
		t.Fatal("unscoped pending key", err)
	}
	expired := p.pages.items[cursor.Cursor]
	expired.until = time.Now().Add(-time.Minute)
	p.pages.items[cursor.Cursor] = expired
	if _, err = p.scan(ctx, Scan{r.Name, "d:", cursor.Cursor}); !errors.Is(err, errCursor) {
		t.Fatal(err)
	}
	p.pages.finish(Page{}, position{next: 1})
	if _, ok := p.pages.items[cursor.Cursor]; ok {
		t.Fatal("expired cursor retained")
	}
}
