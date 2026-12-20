package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/wire"
)

type testVault struct {
	values map[string]string
	reads  int
}

func (v *testVault) get(id string) (string, error) {
	v.reads++
	if value := v.values[id]; value != "" {
		return value, nil
	}
	return "", errSecret
}
func (v *testVault) put(id, value string) error {
	if _, ok := v.values[id]; ok {
		return errConflict
	}
	v.values[id] = value
	return nil
}
func (v *testVault) remove(id string) error { delete(v.values, id); return nil }

// gate:test credentials
func TestCredentials(t *testing.T) {
	ctx := t.Context()
	const marker = "RP_TEST_ONLY_8462"
	const next = "RP_TEST_ONLY_7023"
	const env = "REDISPILOT_SECRET_FIXTURE"
	t.Setenv(env, marker)
	dir := filepath.Join(t.TempDir(), "state")
	v := &testVault{values: map[string]string{}}
	p := local(t, dir, v)
	addr := fixture(t, marker)
	c := seed(t, addr, 0, marker)
	check(t, c.Set(ctx, "d:test", "sample", 0).Err())
	spec := Connection{Name: "managed", Address: addr, Auth: "keychain", Prefix: "d:"}
	if _, err := p.create(ctx, newRecord(spec, ""), "wrong", false); !errors.Is(err, errAuth) {
		t.Fatal("wrong password", err)
	}
	listing, err := p.list(ctx, true)
	check(t, err)
	if len(listing.Connections) != 0 || len(v.values) != 0 {
		t.Fatal("failed create persisted")
	}
	r := newRecord(spec, "")
	saved, err := p.create(ctx, r, marker, false)
	check(t, err)
	if _, err = p.create(ctx, newRecord(spec, ""), marker, false); !errors.Is(err, errConflict) || len(v.values) != 1 {
		t.Fatal("duplicate left credentials", err)
	}
	ext := Connection{Name: "external", Address: addr, Auth: "env", Prefix: "d:"}
	external, err := p.create(ctx, newRecord(ext, env), "", false)
	check(t, err)
	input := Read{KeyInput: KeyInput{"managed", "d:test"}}
	_, err = p.read(ctx, input)
	check(t, err)
	old := p.pools[poolKey{name: "managed"}].client
	_, err = p.remove(ctx, Identity{external.Name, external.Revision})
	check(t, err)
	if os.Getenv(env) != marker {
		t.Fatal("external credential deleted")
	}
	check(t, c.ConfigSet(ctx, "requirepass", next).Err())
	updated, err := p.rotate(ctx, Identity{saved.Name, saved.Revision}, next)
	check(t, err)
	if !errors.Is(old.Ping(ctx).Err(), redis.ErrClosed) || v.values[r.ref] != "" || len(v.values) != 1 {
		t.Fatal("old credential or pool still active")
	}
	_, err = p.read(ctx, input)
	check(t, err)
	listing, err = p.list(ctx, true)
	check(t, err)
	raw, err := json.Marshal(listing)
	check(t, err)
	db, err := os.ReadFile(filepath.Join(dir, "redispilot.db"))
	check(t, err)
	for _, s := range []string{marker, next} {
		if bytes.Contains(db, []byte(s)) || bytes.Contains(raw, []byte(s)) {
			t.Fatal("credential leaked")
		}
	}
	check(t, c.ConfigSet(ctx, "requirepass", marker).Err())
	p.evict(updated.Name, updated.Revision)
	v.reads = 0
	_, err = p.read(ctx, input)
	if !errors.Is(err, errAuth) || v.reads != 2 {
		t.Fatal("expected one credential refresh", err, v.reads)
	}
	_, err = p.remove(ctx, Identity{updated.Name, updated.Revision})
	check(t, err)
	if len(v.values) != 0 {
		t.Fatal("managed credential remains")
	}
}
func TestRevisions(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	a := local(t, dir, nil)
	b := local(t, dir, nil)
	r := newRecord(Connection{Name: "same", Address: fixture(t, ""), Prefix: "p:", Auth: "none"}, "")
	_, err := a.create(ctx, r, "", false)
	check(t, err)
	_, err = b.read(ctx, Read{KeyInput: KeyInput{"same", "p:key"}})
	check(t, err)
	old := b.pools[poolKey{name: "same"}].client
	var wg sync.WaitGroup
	results := make(chan error, 2)
	id := Identity{"same", r.Revision}
	for _, p := range []*pilot{a, b} {
		wg.Go(func() { _, err := p.update(ctx, Update{id, "edit"}); results <- err })
	}
	wg.Wait()
	x, y := <-results, <-results
	if !(x == nil && errors.Is(y, errConflict) || y == nil && errors.Is(x, errConflict)) {
		t.Fatal(x, y)
	}
	_, err = b.read(ctx, Read{KeyInput: KeyInput{"same", "p:key"}})
	check(t, err)
	if !errors.Is(old.Ping(ctx).Err(), redis.ErrClosed) {
		t.Fatal("obsolete pool used")
	}
	if _, err = a.remove(ctx, id); !errors.Is(err, errConflict) {
		t.Fatal("stale removal", err)
	}
	l, err := a.list(ctx, false)
	check(t, err)
	_, err = a.remove(ctx, Identity{"same", l.Connections[0].Revision})
	check(t, err)
	if _, err = b.read(ctx, Read{KeyInput: KeyInput{"same", "p:key"}}); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
}

// gate:test policy
func TestPolicy(t *testing.T) {
	base := Connection{Name: "sample", Address: "127.0.0.1:6379", Prefix: "order:", Auth: "none"}
	for _, change := range []func(*Connection){
		func(c *Connection) { c.Prefix = "*" }, func(c *Connection) { c.DB = -1 },
		func(c *Connection) { c.Auth = "" }, func(c *Connection) { c.Address = "redis://a:b@host:6379" },
		func(c *Connection) { c.Address = "example.test:6379"; c.Auth = "keychain" },
		func(c *Connection) { c.Description = strings.Repeat("x", 161) },
	} {
		c := base
		change(&c)
		if newRecord(c, "").validate() == nil {
			t.Fatal(c)
		}
	}
	base.Auth = "env"
	if newRecord(base, "HOME").validate() == nil {
		t.Fatal("unapproved env")
	}
}

func TestReplyBudget(t *testing.T) {
	var c wire.LimitedConn
	for _, data := range []string{"*2\r\n$5\r", "\n$55\r\n\r\n", "$-1\r\n", "$5368", "70912\r"} {
		if !c.Accept([]byte(data)) {
			t.Fatal("valid fragment rejected")
		}
	}
	if c.Accept([]byte("\n")) {
		t.Fatal("oversized header reached decoder")
	}
}
