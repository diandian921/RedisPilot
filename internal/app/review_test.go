package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gate:test list-window
func TestListWindow(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	pool, e := p.client(ctx, record{Connection: r})
	check(t, e)
	id := func() int64 { v, e := pool.Do(ctx, "CLIENT", "ID").Int64(); check(t, e); return v }
	for _, size := range []int{70000, 1<<20 + 20} {
		key := "d:window"
		check(t, c.Del(ctx, key).Err())
		check(t, c.RPush(ctx, key, "a", "b", "c", "d", strings.Repeat("x", size), "e", "f").Err())
		before := id()
		q := Read{KeyInput: KeyInput{r.Name, key}}
		var got []string
		var skipped, pages int
		for {
			page, e := p.read(ctx, q)
			check(t, e)
			pages++
			skipped += page.Skipped
			for _, v := range page.Items {
				got = append(got, v.Value)
			}
			if !page.Truncated {
				break
			}
			if pages > 7 {
				t.Fatal("cursor loop")
			}
			q.Cursor = page.Cursor
		}
		after := id()
		t.Logf("%d byte item, %d pages, same connection %v", size, pages, before == after)
		if skipped != 1 || !slices.Equal(got, []string{"a", "b", "c", "d", "e", "f"}) {
			t.Fatal(skipped, len(got))
		}
		if size == 70000 && (pages != 1 || before != after) || pages > 2 {
			t.Error("window degraded")
		}
	}
}

// gate:test field-hint
func TestFieldHint(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	key := "d:field"
	for _, n := range []int{2049, 128 << 10, (128 << 10) + 1} {
		check(t, c.HSet(ctx, key, "payload", strings.Repeat("x", n)).Err())
		_, e := p.read(ctx, Read{KeyInput: KeyInput{r.Name, key}, Field: "payload"})
		if e == nil {
			t.Fatal(n)
		}
		if n <= 128<<10 && (!strings.Contains(e.Error(), "field_pages") || !strings.Contains(e.Error(), "-field-pages")) {
			t.Error("missing paging hint", e)
		}
		if n > 128<<10 && (!strings.Contains(e.Error(), "128 KiB") || strings.Contains(e.Error(), "field_pages")) {
			t.Error("misleading hint", e)
		}
	}
}

// gate:test failed-refresh
func TestFailedRefresh(t *testing.T) {
	p, _, _, d := lab(t)
	file := filepath.Join(t.TempDir(), "clients")
	check(t, os.WriteFile(file, []byte("a reader "+tokenA), 0600))
	h := &sharedHTTP{}
	defer h.close()
	first, e := h.refresh(p, d, file)
	check(t, e)
	calls := 0
	same, e := h.refreshFrom(p, d, file, func(path string) ([]byte, error) {
		calls++
		if calls == 1 {
			return nil, errClients
		}
		return clientData(path)
	})
	check(t, e)
	if calls != 2 || same["a"] != first["a"] {
		t.Fatal("one failed read retired a live identity")
	}
	calls = 0
	if stale, e := h.refreshFrom(p, d, file, func(string) ([]byte, error) { calls++; return nil, errClients }); !errors.Is(e, errClients) || stale != nil || calls != 2 {
		t.Fatal("persistent failures must fail closed", e, calls)
	}
	if _, e = h.verifier(p, d, file+".missing")(t.Context(), tokenA, nil); e == nil {
		t.Fatal("stale credential")
	}
	restored, e := h.refresh(p, d, file)
	check(t, e)
	if restored["a"].userID == first["a"].userID {
		t.Fatal("old session resurrected")
	}
	if restored["a"].quota != first["a"].quota {
		t.Error("read failure reset quota")
	}
}

// gate:test window-continuation
func TestWindowContinuation(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	key := "d:multi"
	for i := range 18 {
		value := strings.Repeat(string(rune('a'+i)), 1300)
		if i == 16 {
			value = strings.Repeat("x", 1<<20)
		}
		check(t, c.RPush(ctx, key, value).Err())
	}
	q := Read{KeyInput: KeyInput{r.Name, key}}
	var got string
	skipped := 0
	for i := 0; ; i++ {
		page, e := p.read(ctx, q)
		check(t, e)
		for _, v := range page.Items {
			got += v.Value[:1]
		}
		skipped += page.Skipped
		if !page.Truncated {
			break
		}
		if i > 18 {
			t.Fatal("never finished")
		}
		q.Cursor = page.Cursor
	}
	if got != "abcdefghijklmnopr" || skipped != 1 {
		t.Fatal(got, skipped)
	}
}
