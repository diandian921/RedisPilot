package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// Signal dispatch without changing the call or the Redis response.
type observeDelete struct {
	lostReply
	started chan struct{}
}

func (h *observeDelete) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "del" {
			h.count++
			if h.count == 1 {
				close(h.started)
			}
		}
		return next(ctx, cmd)
	}
}
func TestReadDuringSlowMutation(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state")
	p := local(t, path, nil)
	independent := local(t, path, nil)
	create := func(name string) (Connection, *redis.Client) {
		addr := fixture(t, "")
		c := seed(t, addr, 0, "")
		check(t, c.Set(ctx, "d:item", name, 0).Err())
		r, e := p.create(ctx, newRecord(Connection{Name: name, Address: addr, Auth: "none", Prefix: "d:"}, ""), "", false)
		check(t, e)
		return r, c
	}
	a, ca := create("A")
	b, cb := create("B")
	readB := func(c context.Context, owner *pilot) error {
		page, err := owner.read(c, Read{KeyInput: KeyInput{b.Name, "d:item"}})
		if err == nil && (page.Value == nil || *page.Value != "B") {
			return errors.New("wrong fixture")
		}
		return err
	}
	check(t, readB(ctx, p))
	check(t, readB(ctx, independent))
	pool, err := p.client(ctx, record{Connection: a})
	check(t, err)
	check(t, pool.Ping(ctx).Err())
	hook := &observeDelete{started: make(chan struct{})}
	pool.AddHook(hook)
	check(t, ca.Do(ctx, "CLIENT", "PAUSE", 1300, "WRITE").Err())
	done := make(chan error, 1)
	go func() {
		result, err := p.mutate(ctx, deployment{interactive: true, deleteID: a.ID}, Write{Identity: Identity{a.Name, a.Revision}, Key: "d:item", Action: "delete"}, func(context.Context, string) bool { return true })
		if err == nil && !result.Applied {
			err = errors.New("missing synthetic delete")
		}
		done <- err
	}()
	select {
	case <-hook.started:
	case <-time.After(time.Second):
		t.Fatal("setup failure")
	}
	count := p.db.reader.Stats().WaitCount
	start := time.Now()
	check(t, cb.Ping(ctx).Err())
	check(t, readB(ctx, independent))
	other := time.Since(start)
	c, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	short := readB(c, p)
	start = time.Now()
	long := readB(ctx, p)
	delay := time.Since(start)
	check(t, <-done)
	check(t, long)
	if hook.count != 1 || ca.Exists(ctx, "d:item").Val() != 0 {
		t.Fatal("fixture invalid")
	}
	t.Logf("independent B=%v shared B short=%v shared B full=%v SQLite waits=%d A dispatches=%d", other, short, delay, p.db.reader.Stats().WaitCount-count, hook.count)
	if short != nil || delay > 500*time.Millisecond {
		t.Error("B blocked by unrelated A")
	}
}

// gate:test read-acl
func TestReadACL(t *testing.T) {
	ctx := t.Context()
	p, c, r, _ := lab(t)
	check(t, c.Set(ctx, "d:test", "ok", time.Minute).Err())
	in := Read{KeyInput: KeyInput{r.Name, "d:test"}}
	_, err := p.read(ctx, in)
	check(t, err)
	check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-getrange").Err())
	raw := c.GetRange(ctx, in.Key, 0, 1).Err()
	if !redis.HasErrorPrefix(raw, "NOPERM") {
		t.Fatal("control did not encounter ACL denial")
	}
	_, err = p.read(ctx, in)
	t.Logf("redis=NOPERM pilot=%v", err)
	if !errors.Is(err, errACL) {
		t.Error("read error does not distinguish missing permission")
	}
}

// gate:test mutation-serialization
func TestMutationSerialization(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	yes := func(context.Context, string) bool { return true }
	grant, err := p.changeAccess(ctx, d, AccessChange{Identity{r.Name, r.Revision}, "delete"}, yes)
	check(t, err)
	id := Identity{r.Name, grant.Revision}
	check(t, c.Set(ctx, "d:one", "keep", time.Minute).Err())
	check(t, c.Set(ctx, "d:two", "keep", time.Minute).Err())
	pool, err := p.client(ctx, record{Connection: grant})
	check(t, err)
	hook := &observeDelete{started: make(chan struct{})}
	pool.AddHook(hook)
	check(t, c.Do(ctx, "CLIENT", "PAUSE", 850, "WRITE").Err())
	done := make(chan error, 1)
	go func() {
		result, e := p.mutate(ctx, d, Write{Identity: id, Key: "d:one", Action: "delete"}, nil)
		if e == nil && !result.Applied {
			e = errors.New("first delete not applied")
		}
		done <- e
	}()
	select {
	case <-hook.started:
	case <-time.After(2 * time.Second):
		t.Fatal("no dispatch")
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	_, err = p.mutate(short, d, Write{Identity: id, Key: "d:two", Action: "delete"}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("queued mutation: %v", err)
	}
	revoked, err := p.changeAccess(ctx, d, AccessChange{id, defaultAccess}, yes)
	check(t, err)
	check(t, <-done)
	for _, tc := range []struct {
		rev  string
		want error
	}{{grant.Revision, errConflict}, {revoked.Revision, errDenied}} {
		_, err = p.mutate(ctx, d, Write{Identity: Identity{r.Name, tc.rev}, Key: "d:two", Action: "delete"}, nil)
		if !errors.Is(err, tc.want) {
			t.Fatal("revoke", err)
		}
	}
	if hook.count != 1 || c.Get(ctx, "d:two").Val() != "keep" {
		t.Fatal("extra dispatch")
	}
}
