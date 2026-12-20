package app

import (
	"context"
	"errors"
	"testing"

	"github.com/diandian921/RedisPilot/internal/policy"
)

// gate:test session-boundaries
func TestSessionBoundaries(t *testing.T) {
	p, c, r, d := lab(t)
	ctx := t.Context()
	check(t, c.Set(ctx, "d:test", "original", 0).Err())
	id := Identity{r.Name, r.Revision}
	never := func(context.Context, string) bool { t.Fatal("unauthorized approval"); return true }
	for _, view := range []*pilot{
		p.sharedState.session("restricted", policy.Reader, policy.Scope{r.ID: policy.Scan}, d),
		p.sharedState.session("legacy", policy.Reader, nil, d),
		p.sharedState.session("wrong-role", policy.Admin, policy.Scope{r.ID: policy.Read}, d),
	} {
		if view.privileged {
			t.Fatal("reader in privileged pool")
		}
		for _, op := range []policy.Action{policy.Set, policy.HSet, policy.Delete} {
			w := Write{Identity: id, Action: op, Key: "d:test"}
			if op == policy.HSet {
				w.Field = "f"
			}
			if _, e := view.mutate(ctx, d, w, never); !errors.Is(e, errDenied) {
				t.Fatal(op, e)
			}
		}
		_, a := view.changeAccess(ctx, d, AccessChange{id, "write"}, never)
		_, b := view.remove(ctx, id)
		_, x := view.create(ctx, newRecord(r, ""), "", false)
		_, y := view.update(ctx, Update{id, "changed"})
		_, z := view.rotate(ctx, id, "")
		_, g := view.activate(ctx, id)
		for _, e := range []error{a, b, x, y, z, g} {
			if !errors.Is(e, errDenied) {
				t.Fatal(e)
			}
		}
		if _, e := newServer(view, d); e != nil {
			t.Fatal(e)
		}
	}
	if len(p.pools) != 0 || c.Get(ctx, "d:test").Val() != "original" {
		t.Fatal("unauthorized dispatch")
	}
	if _, e := p.authorize(ctx, "bad name", "d:test", policy.Read); !errors.Is(e, errInvalid) {
		t.Fatal(e)
	}
	// This layer must reject unknown actions even if a future caller
	// reaches it without going through authorize.
	if d.allows(r.ID, "unknown") || d.mode(r, "unknown") != "disabled" {
		t.Fatal("unknown action accepted by deployment")
	}
	if _, e := p.authorize(ctx, r.Name, "d:test", "unknown"); !errors.Is(e, errDenied) {
		t.Fatal(e)
	}
	manager := p.sharedState.session("manager", policy.Manager, nil, d)
	if _, e := manager.changeAccess(ctx, d, AccessChange{id, "write"}, never); !errors.Is(e, errDenied) {
		t.Fatal(e)
	}
}
