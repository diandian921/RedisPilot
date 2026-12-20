package app

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// gate:test reload-identity
func TestReloadIdentity(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	check(t, c.Set(ctx, "d:x", "v", 0).Err())
	path := filepath.Join(t.TempDir(), "clients")
	expiry := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	save := func(line string) {
		check(t, os.WriteFile(path+".new", []byte("fixed reader "+tokenB+"\n"+line), 0600))
		check(t, os.Rename(path+".new", path))
		check(t, os.Chtimes(path, time.Unix(100, 0), time.Unix(100, 0)))
	}
	row := func(token, op string) string { return "a reader " + token + " " + expiry + " " + r.ID + ":" + op }
	save(row(tokenA, "read"))
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	h, err := newSharedHTTP(p, d, httpConfig{listen: addr, clients: path}, addr)
	check(t, err)
	srv.Config.Handler = h
	srv.Start()
	defer srv.Close()
	defer h.close()
	a := httpClient(t, srv.URL, tokenA)
	b := httpClient(t, srv.URL, tokenB)
	key := KeyInput{r.Name, "d:x"}
	check(t, call(ctx, a, "read", key, &Page{}))
	original := h.clients["a"]
	save(row(tokenA, "inspect"))
	if call(ctx, a, "read", key, &Page{}) == nil {
		t.Fatal("stale session")
	}
	check(t, call(ctx, b, "read", key, &Page{}))
	next := httpClient(t, srv.URL, tokenA)
	check(t, call(ctx, next, "inspect", key, &Page{}))
	if call(ctx, next, "read", key, &Page{}) == nil {
		t.Fatal("stale grant")
	}
	save(row(tokenC, "read"))
	if call(ctx, next, "inspect", key, &Page{}) == nil {
		t.Fatal("rotated token")
	}
	check(t, call(ctx, httpClient(t, srv.URL, tokenC), "read", key, &Page{}))
	if h.clients["a"].quota != original.quota || h.clients["a"].userID == original.userID {
		t.Fatal("quota or identity")
	}
	save("a manager " + tokenC + "\nnew reader " + tokenD)
	check(t, call(ctx, httpClient(t, srv.URL, tokenD), "inspect", key, &Page{}))
	if h.clients["a"].role != "manager" {
		t.Fatal("stale role")
	}
	save("")
	if _, e := h.verifier(p, d, path)(ctx, tokenC, nil); e == nil {
		t.Fatal("deleted identity")
	}
	check(t, call(ctx, b, "read", key, &Page{}))
	check(t, os.Remove(path))
	if _, e := h.refresh(p, d, path); e == nil {
		t.Fatal("missing clients accepted")
	}
	if _, e := newSharedHTTP(p, d, httpConfig{listen: addr, clients: path}, addr); e == nil {
		t.Fatal("missing clients at start")
	}
	h.close()
	if _, e := h.refresh(p, d, path); e == nil {
		t.Fatal("resurrected closed server")
	}
}
