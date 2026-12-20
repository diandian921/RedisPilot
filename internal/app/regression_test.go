package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// Force a genuine expiry in the gap between two reads on a real, disposable Redis.
type boundary struct {
	lostReply
	when   string
	action func()
}

func (b *boundary) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		e := next(ctx, cmd)
		if e == nil && cmd.Name() == b.when && b.count == 0 {
			b.count++
			b.action()
		}
		return e
	}
}
func TestQARaceRead(t *testing.T) {
	for _, step := range []string{"type", "pttl"} {
		t.Run(step, func(t *testing.T) {
			ctx := t.Context()
			p, c, r, _ := lab(t)
			k := KeyInput{r.Name, "d:short"}
			check(t, c.Set(ctx, k.Key, "abcdef", time.Minute).Err())
			pool, e := p.client(ctx, record{Connection: r})
			check(t, e)
			h := &boundary{when: step, action: func() {
				check(t, c.PExpire(ctx, k.Key, time.Millisecond).Err())
				time.Sleep(time.Millisecond * 12)
				x, e := c.Exists(ctx, k.Key).Result()
				check(t, e)
				if x != 0 {
					t.Fatal("expiry precondition")
				}
			}}
			pool.AddHook(h)
			var page Page
			if step == "type" {
				page, e = p.read(ctx, Read{KeyInput: k})
			} else {
				page, e = p.inspect(ctx, k)
			}
			check(t, e)
			if h.count != 1 {
				t.Fatal("hook")
			}
			raw, _ := json.Marshal(page)
			t.Logf("before=abcdef after=absent reported=%s", raw)
			if page.Type != "none" {
				t.Error("reported non-existent state")
			}
		})
	}
}
func TestQAPools(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	p := local(t, dir, nil)
	editor := local(t, dir, nil)
	addr := fixture(t, "")
	for i := range 33 {
		r := newRecord(Connection{Name: fmt.Sprintf("demo%d", i), Address: addr, Prefix: "q:", Auth: "none"}, "")
		_, e := editor.create(ctx, r, "", false)
		check(t, e)
		_, e = p.inspect(ctx, KeyInput{r.Name, "q:any"})
		check(t, e)
		_, e = editor.remove(ctx, Identity{r.Name, r.Revision})
		check(t, e)
		l, e := p.list(ctx, true)
		check(t, e)
		if len(l.Connections) != 0 {
			t.Fatal("still registered")
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var count uint32
	for _, v := range p.pools {
		count += v.client.PoolStats().TotalConns
	}
	t.Logf("registrations=0 cached pools=%d live connections=%d", len(p.pools), count)
	if len(p.pools) != 0 || count != 0 {
		t.Error("pools remained after listing")
	}
}

// A delayed credential provider is represented by an in-memory stub. No OS vault.
type slowVault struct {
	testVault
	entered chan struct{}
}

func (v *slowVault) get(_ string) (string, error) {
	close(v.entered)
	time.Sleep(4 * time.Second)
	return "", errSecret
}
func TestQAVault(t *testing.T) {
	ctx := t.Context()
	v := &slowVault{entered: make(chan struct{})}
	p := local(t, filepath.Join(t.TempDir(), "state"), v)
	addr := fixture(t, "")
	fast := newRecord(Connection{Name: "fast", Address: addr, Prefix: "q:", Auth: "none"}, "")
	slow := newRecord(Connection{Name: "slow", Address: addr, Prefix: "q:", Auth: "keychain"}, "")
	check(t, p.db.insert(ctx, fast, false))
	check(t, p.db.insert(ctx, slow, false))
	key := KeyInput{"fast", "q:healthy"}
	_, e := p.inspect(ctx, key)
	check(t, e)
	done := make(chan error, 1)
	go func() { _, err := p.inspect(ctx, KeyInput{"slow", "q:slow"}); done <- err }()
	select {
	case <-v.entered:
	case <-time.After(time.Second):
		t.Fatal("test precondition")
	}
	start := time.Now()
	_, e = p.inspect(ctx, key)
	delay := time.Since(start)
	slowErr := <-done
	total := time.Since(start)
	t.Logf("warm unrelated query elapsed=%v err=%v delayed query elapsed=%v err=%v", delay, e, total, slowErr)
	if !errors.Is(slowErr, errTimeout) || total > 3500*time.Millisecond {
		t.Error("slow credential lookup exceeded deadline", slowErr, total)
	}
	_, err := p.inspect(ctx, key)
	check(t, err)
	if e != nil || delay > time.Second {
		t.Error("unrelated query failed or took over one second")
	}
}

func TestExternalRemovalWhileIdle(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	p, e := openPilotWithInterval(dir, nil, 25*time.Millisecond)
	check(t, e)
	t.Cleanup(p.close)
	editor := local(t, dir, nil)
	r := newRecord(Connection{Name: "idle", Address: fixture(t, ""), Prefix: "q:", Auth: "none"}, "")
	_, e = editor.create(ctx, r, "", false)
	check(t, e)
	_, e = p.inspect(ctx, KeyInput{r.Name, "q:test"})
	check(t, e)
	p.mu.Lock()
	old := p.pools[poolKey{name: r.Name}].client
	p.mu.Unlock()
	_, e = editor.remove(ctx, Identity{r.Name, r.Revision})
	check(t, e)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		n := len(p.pools)
		p.mu.Unlock()
		if n == 0 && errors.Is(old.Ping(ctx).Err(), redis.ErrClosed) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("idle owner failed to retire removed pool")
}

type pausedVault struct {
	testVault
	entered chan struct{}
	resume  chan struct{}
}

func (v *pausedVault) get(string) (string, error) {
	close(v.entered)
	<-v.resume
	return "fixture", nil
}

// gate:test revision-during-credential-lookup
func TestRevisionDuringCredentialLookup(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	v := &pausedVault{entered: make(chan struct{}), resume: make(chan struct{})}
	p := local(t, dir, v)
	editor := local(t, dir, nil)
	r := newRecord(Connection{Name: "pending", Address: fixture(t, "fixture"), Prefix: "q:", Auth: "keychain"}, "")
	check(t, p.db.insert(ctx, r, false))
	done := make(chan error, 1)
	go func() { _, err := p.inspect(ctx, KeyInput{r.Name, "q:any"}); done <- err }()
	select {
	case <-v.entered:
	case <-time.After(time.Second):
		t.Fatal("lookup not started")
	}
	cancelCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err := p.inspect(cancelCtx, KeyInput{r.Name, "q:any"})
	if !errors.Is(err, errTimeout) {
		t.Errorf("coalesced waiter: %v", err)
	}
	_, err = editor.update(ctx, Update{Identity{r.Name, r.Revision}, "edited"})
	close(v.resume)
	check(t, err)
	if err = <-done; !errors.Is(err, errConflict) {
		t.Fatal("accepted outdated result", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pools) != 0 {
		t.Fatal("published stale pool")
	}
}

func TestHashExpiry(t *testing.T) {
	for _, step := range []string{"hstrlen", "pttl", "type"} {
		t.Run(step, func(t *testing.T) {
			p, c, r, _ := lab(t)
			ctx := t.Context()
			k := KeyInput{r.Name, "d:hash"}
			check(t, c.HSet(ctx, k.Key, "field", "value").Err())
			pool, err := p.client(ctx, record{Connection: r})
			check(t, err)
			h := &boundary{when: step, action: func() { check(t, c.Del(ctx, k.Key).Err()) }}
			pool.AddHook(h)
			var out Page
			switch step {
			case "pttl":
				out, err = p.inspect(ctx, k)
			case "type":
				out, err = p.read(ctx, Read{KeyInput: k})
			case "hstrlen":
				out, err = p.read(ctx, Read{KeyInput: k, Field: "field"})
			}
			check(t, err)
			if h.count != 1 || out.Type != "none" || out.TTL != nil || out.Length != nil || out.Value != nil || len(out.Entries) > 0 {
				t.Fatal("stale hash", out)
			}
			check(t, c.HSet(ctx, k.Key, "field", "").Err())
			field, err := p.read(ctx, Read{KeyInput: k, Field: "absent"})
			check(t, err)
			if field.Type != "hash" || len(field.Entries) != 0 {
				t.Fatal("missing field mistaken for missing key")
			}
		})
	}
}
