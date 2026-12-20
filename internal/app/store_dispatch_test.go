package app

import (
	"errors"
	"testing"
)

// gate:test storage-dispatch
func TestStorageDispatch(t *testing.T) {
	ctx := t.Context()
	p, _, row, _ := lab(t)
	r, err := p.db.get(ctx, row.Name, false)
	check(t, err)
	never := func() (MutationResult, error) {
		t.Fatal("dispatched without the registry lock")
		return MutationResult{}, nil
	}
	stale := r
	stale.Revision = "stale"
	if _, e := p.db.withCurrent(ctx, stale, "d:x", never); !errors.Is(e, errConflict) {
		t.Fatal(e)
	}
	if _, e := p.db.changeAccess(ctx, stale, locked); !errors.Is(e, errConflict) {
		t.Fatal(e)
	}
	_, err = p.db.ExecContext(ctx, "BEGIN IMMEDIATE")
	check(t, err)
	if _, e := p.db.withCurrent(ctx, r, "d:x", never); e == nil {
		t.Fatal("nested transaction")
	}
	_, err = p.db.ExecContext(ctx, "ROLLBACK")
	check(t, err)
	_, err = p.db.ExecContext(ctx, "DROP TABLE connections")
	check(t, err)
	if _, e := p.db.withCurrent(ctx, r, "d:x", never); e == nil {
		t.Fatal("missing table")
	}
	check(t, p.db.DB.Close())
	if _, e := p.db.withCurrent(ctx, r, "d:x", never); e == nil {
		t.Fatal("closed database")
	}
}
