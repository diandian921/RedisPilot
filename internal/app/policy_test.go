package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"
)

// gate:test grant-boundaries
func TestGrantBoundaries(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	id := Identity{r.Name, r.Revision}
	check(t, c.Set(ctx, "d:item", "retained", time.Minute).Err())
	never := func(context.Context, string) bool { t.Fatal("invalid grant reached approval"); return true }
	if d.allows("", "delete") {
		t.Fatal("missing identity permitted")
	}
	for _, tc := range []struct {
		name   string
		limits deployment
		who    Identity
		access string
		ask    confirm
		want   error
	}{
		{"missing", d, Identity{"absent", id.Revision}, "write", never, errMissing},
		{"stale", d, Identity{r.Name, "old"}, "delete", never, errConflict},
		{"noManager", deployment{interactive: true, writeID: r.ID}, id, "write", never, errDenied},
		{"noInteraction", deployment{manage: true, writeID: r.ID}, id, "write", never, errDenied},
		{"noForm", d, id, "delete", nil, errDenied},
		{"differentID", deployment{manage: true, interactive: true, writeID: "other"}, id, "write", never, errDenied},
		{"unknownAccess", d, id, "all", never, errInvalid},
		{"writeCeiling", deployment{manage: true, interactive: true, deleteID: r.ID}, id, "write-delete", never, errDenied},
		{"deleteCeiling", deployment{manage: true, interactive: true, writeID: r.ID}, id, "write-delete", never, errDenied},
		{"decline", d, id, "write-delete", func(context.Context, string) bool { return false }, errDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := p.changeAccess(ctx, tc.limits, AccessChange{tc.who, tc.access}, tc.ask)
			if !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			got, e := p.db.get(ctx, r.Name, false)
			check(t, e)
			if got.Connection != r {
				t.Fatal("denied grant changed record")
			}
		})
	}
	// A separate edit during approval wins. The grant must not follow it.
	_, err := p.changeAccess(ctx, d, AccessChange{id, "write-delete"}, func(ctx context.Context, _ string) bool {
		_, e := p.update(ctx, Update{id, "concurrent"})
		check(t, e)
		return true
	})
	if !errors.Is(err, errConflict) {
		t.Fatal("grant ignored revision conflict", err)
	}
	cur, err := p.db.get(ctx, r.Name, false)
	check(t, err)
	if cur.Access != defaultAccess || cur.Description != "concurrent" {
		t.Fatal("lost concurrent edit")
	}
	yes := func(context.Context, string) bool { return true }
	granted, err := p.changeAccess(ctx, d, AccessChange{Identity{r.Name, cur.Revision}, "write-delete"}, yes)
	check(t, err)
	if d.mode(granted, "delete") != "persistent" || d.mode(granted, "hset") != "persistent" {
		t.Fatal("missing grant")
	}
	w := Write{Identity: Identity{r.Name, granted.Revision}, Action: "delete", Key: "d:item"}
	if _, err = p.mutate(ctx, deployment{}, w, never); !errors.Is(err, errDenied) {
		t.Fatal("grant exceeded deployment", err)
	}
	w.Name = "missing"
	if _, err = p.mutate(ctx, d, w, never); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
	if c.Get(ctx, w.Key).Val() != "retained" {
		t.Fatal("unexpected data change")
	}
}

// gate:test final-write-check
func TestFinalWriteCheck(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	w := Write{Identity: Identity{r.Name, r.Revision}, Action: "delete", Key: "d:one"}
	check(t, c.Set(ctx, w.Key, "kept", time.Minute).Err())
	// Keep a warm stale pool as a second process updates the database.
	_, err := p.client(ctx, record{Connection: r})
	check(t, err)
	_, err = p.mutate(ctx, d, w, func(ctx context.Context, _ string) bool {
		next := r
		next.Revision = "other"
		check(t, p.db.revise(ctx, record{Connection: next}, r.Revision, false))
		return true
	})
	if !errors.Is(err, errConflict) || c.Get(ctx, w.Key).Val() != "kept" {
		t.Fatal("stale pool dispatched", err)
	}
	if _, err = p.db.Exec("DROP TABLE connections"); err != nil {
		t.Fatal(err)
	}
	if _, err = p.removeFromMCP(ctx, w.Identity); err == nil || errors.Is(err, errMissing) {
		t.Fatal("lost registry failure")
	}
	conn, err := p.db.Conn(ctx)
	check(t, err)
	defer conn.Close()
	if err = checkCurrent(ctx, conn, record{Connection: r}, w.Key); err == nil || errors.Is(err, errConflict) {
		t.Fatal("registry error was masked")
	}
}

// gate:test approval-capacity
func TestApprovalCapacity(t *testing.T) {
	q := challenges[string]{items: map[string]challenge[string]{}}
	session := new(mcp.ServerSession)
	for range 64 {
		if q.issue(session, "item", "approve") == nil {
			t.Fatal("early refusal")
		}
	}
	if q.issue(session, "item", "approve") != nil {
		t.Fatal("unbounded approvals")
	}
	for token, ch := range q.items {
		ch.until = time.Now().Add(-time.Second)
		q.items[token] = ch
		if q.issue(session, "item", "approve") == nil || len(q.items) != 64 {
			t.Fatal("expired request not collected")
		}
		if _, ok := q.items[token]; ok {
			t.Fatal("expired request still pending")
		}
		break
	}
}

type changeAfterType struct {
	lostReply
	edit func() error
}

func (h *changeAfterType) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if err == nil && cmd.Name() == "type" {
			h.count++
			return h.edit()
		}
		return err
	}
}

// gate:test watched-write-conflict
func TestWatchedWriteConflict(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	key := "d:race"
	check(t, c.Set(ctx, key, "before", time.Minute).Err())
	pool, err := p.client(ctx, record{Connection: r})
	check(t, err)
	h := &changeAfterType{edit: func() error { return c.Set(ctx, key, "external", time.Minute).Err() }}
	pool.AddHook(h)
	w := Write{Identity: Identity{r.Name, r.Revision}, Action: "set", Key: key, Value: "mine"}
	yes := func(context.Context, string) bool { return true }
	_, err = p.mutate(ctx, d, w, yes)
	if err == nil || err.Error() != "key changed; operation aborted" || h.count != 1 || c.Get(ctx, key).Val() != "external" {
		t.Fatal("conflict not preserved", err, h.count)
	}
	check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-type").Err())
	_, err = p.mutate(ctx, d, w, yes)
	if !errors.Is(err, errACL) || c.Get(ctx, key).Val() != "external" {
		t.Fatal("TYPE denial", err)
	}
}

// gate:test mutation-writer-busy
func TestMutationWriterBusy(t *testing.T) {
	p, c, r, d := lab(t)
	ctx := t.Context()
	check(t, c.Set(ctx, "d:busy", "intact", time.Minute).Err())
	check(t, c.Ping(ctx).Err())
	// A different SQLite writer holds the reservation across our final check.
	_, err := p.db.Exec("PRAGMA busy_timeout=30")
	check(t, err)
	var seq int
	var name, path string
	check(t, p.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path))
	other, err := sql.Open("sqlite", path)
	check(t, err)
	defer other.Close()
	_, err = other.Exec("BEGIN IMMEDIATE")
	check(t, err)
	defer other.Exec("ROLLBACK")
	w := Write{Identity: Identity{r.Name, r.Revision}, Action: "delete", Key: "d:busy"}
	_, err = p.mutate(ctx, d, w, func(context.Context, string) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "SQLITE_BUSY") || c.Get(ctx, w.Key).Val() != "intact" {
		t.Fatal("busy writer did not prevent delete", err)
	}
}
