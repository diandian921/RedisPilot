package app

import (
	"context"
	"crypto/tls"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

type faultVault struct {
	testVault
	failPut, failRemove bool
	removed             string
}

func (v *faultVault) put(id, value string) error {
	if v.failPut {
		return errSecret
	}
	return v.testVault.put(id, value)
}
func (v *faultVault) remove(id string) error {
	v.removed = id
	if v.failRemove {
		return errSecret
	}
	return v.testVault.remove(id)
}

// gate:test rotation-failures
func TestRotationFailures(t *testing.T) {
	ctx := t.Context()
	v := &faultVault{testVault: testVault{values: map[string]string{}}}
	p := local(t, filepath.Join(t.TempDir(), "state"), v)
	const value = "isolated-fixture"
	r := newRecord(Connection{Name: "protected", Address: fixture(t, value), Prefix: "d:", Auth: "keychain"}, "")
	id := Identity{r.Name, r.Revision}
	for _, approve := range []bool{true, false} {
		input := value
		if !approve {
			input = ""
		}
		if _, e := p.create(ctx, r, input, approve); !errors.Is(e, errInvalid) {
			t.Fatal("invalid credential source", e)
		}
	}
	v.failPut = true
	if _, e := p.create(ctx, r, value, false); !errors.Is(e, errSecret) {
		t.Fatal(e)
	}
	if _, e := p.db.get(ctx, r.Name, false); !errors.Is(e, errMissing) {
		t.Fatal("registered without secret", e)
	}
	v.failPut = false
	_, err := p.create(ctx, r, value, false)
	check(t, err)
	old, err := p.client(ctx, r)
	check(t, err)
	unchanged := func(t *testing.T) {
		t.Helper()
		got, e := p.db.get(ctx, r.Name, false)
		check(t, e)
		if got != r || len(v.values) != 1 || v.values[r.ref] != value {
			t.Fatal("changed state after failed rotation")
		}
		current, e := p.client(ctx, r)
		check(t, e)
		if current != old {
			t.Fatal("evicted working pool")
		}
		check(t, current.Ping(ctx).Err())
	}
	for _, tc := range []struct {
		name  string
		who   Identity
		input string
		want  error
	}{
		{"missing", Identity{"missing", "rev"}, value, errMissing},
		{"stale", Identity{r.Name, "old"}, value, errConflict},
		{"empty", id, "", errInvalid},
		{"probe", id, "incorrect", errAuth},
		{"vault", id, value, errSecret},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v.failPut = tc.name == "vault"
			_, e := p.rotate(ctx, tc.who, tc.input)
			if !errors.Is(e, tc.want) {
				t.Fatal(e)
			}
			unchanged(t)
		})
	}
	v.failPut = false
	// Abort the real SQLite update after storing the fresh credential.
	_, err = p.db.Exec("CREATE TRIGGER fail_update BEFORE UPDATE ON connections BEGIN SELECT RAISE(ABORT,'rotation aborted'); END")
	check(t, err)
	_, err = p.rotate(ctx, id, value)
	if err == nil || !strings.Contains(err.Error(), "rotation aborted") || v.removed == "" || v.removed == r.ref {
		t.Fatal("new credential not compensated", err)
	}
	unchanged(t)
	_, err = p.db.Exec("DROP TRIGGER fail_update")
	check(t, err)
	v.failRemove = true
	changed, err := p.rotate(ctx, id, value)
	if err == nil || !strings.Contains(err.Error(), "old keychain entry") || v.removed != r.ref {
		t.Fatal("cleanup failure was hidden", err)
	}
	got, err := p.db.get(ctx, r.Name, false)
	check(t, err)
	if got.Revision == r.Revision || got.Connection != changed || got.ref == r.ref || len(v.values) != 2 || v.values[got.ref] != value || !errors.Is(old.Ping(ctx).Err(), redis.ErrClosed) {
		t.Fatal("committed rotation rolled back or stale pool reused")
	}
	check(t, p.probe(ctx, got, ""))
}

// gate:test credential-policy
func TestCredentialPolicy(t *testing.T) {
	ctx := t.Context()
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	r := newRecord(Connection{Name: "pending", Address: fixture(t, "fixture"), Prefix: "d:", Auth: "none"}, "")
	for _, invalid := range []record{{Connection: Connection{Name: "pending", Address: r.Address, Prefix: "d:", Auth: "keychain"}}, {Connection: r.Connection, ref: "unexpected"}, {}} {
		if !errors.Is(p.probe(ctx, invalid, ""), errInvalid) {
			t.Fatal("invalid probe")
		}
		if _, err := p.create(ctx, invalid, "", false); !errors.Is(err, errInvalid) {
			t.Fatal(err)
		}
	}
	bad := r
	bad.TLS = true
	if bad.validate() == nil {
		t.Fatal("TLS on unix socket")
	}
	secured := r
	secured.Address = "example.invalid:6379"
	secured.Auth = "env"
	secured.ref = "REDISPILOT_SECRET_TEST"
	if secured.validate() == nil {
		t.Fatal("remote password without TLS")
	}
	secured.TLS = true
	check(t, secured.validate())
	c := secured.client("fixture")
	defer c.Close()
	if tc := c.Options().TLSConfig; tc == nil || tc.MinVersion != tls.VersionTLS12 || tc.ServerName != "example.invalid" || tc.InsecureSkipVerify {
		t.Fatal("TLS verification settings")
	}
	_, err := p.create(ctx, r, "", true)
	check(t, err)
	id := Identity{r.Name, r.Revision}
	if _, err = p.activate(ctx, Identity{r.Name, "stale"}); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if _, err = p.activate(ctx, id); !errors.Is(err, errAuth) {
		t.Fatal(err)
	}
	if _, err = p.db.get(ctx, r.Name, false); !errors.Is(err, errMissing) {
		t.Fatal("failed activation is live")
	}
	_, err = p.remove(ctx, id)
	check(t, err)
	if _, err = p.remove(ctx, id); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
	if _, err = p.update(ctx, Update{Identity: id}); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
	if _, err = p.read(ctx, Read{KeyInput: KeyInput{"?", "d:k"}}); !errors.Is(err, errInvalid) {
		t.Fatal(err)
	}
	if classify(errors.New("private details")) != errRedis {
		t.Fatal("leaked internal error")
	}
	check(t, p.db.insert(ctx, r, false))
	if _, err = p.inspect(ctx, KeyInput{r.Name, "d:key"}); !errors.Is(err, errAuth) {
		t.Fatal(err)
	}
}

// gate:test pool-failures
func TestPoolFailures(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.readSecret(cancelled, "unused"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := p.client(cancelled, record{Connection: r}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	missing := newRecord(Connection{Name: "missing", Address: r.Address, Prefix: "d:", Auth: "none"}, "")
	if _, err := p.client(ctx, missing); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
	check(t, c.Ping(ctx).Err())
	// Closing the owner must also stop new vault lookups.
	p.close()
	if _, err := p.readSecret(ctx, "unused"); !errors.Is(err, errSecret) {
		t.Fatal(err)
	}
}

// Simulate the other caller publishing a pool while a keychain lookup is
// blocked. The slow caller must reuse the winner or reject a new revision.
// gate:test concurrent-pool-publication
func TestConcurrentPoolPublication(t *testing.T) {
	for _, newer := range []bool{false, true} {
		ctx := t.Context()
		v := &pausedVault{entered: make(chan struct{}), resume: make(chan struct{})}
		p := local(t, filepath.Join(t.TempDir(), "state"), v)
		r := newRecord(Connection{Name: "race", Auth: "keychain", Prefix: "d:", Address: fixture(t, "fixture")}, "")
		check(t, p.db.insert(ctx, r, false))
		winner := r.client("fixture")
		check(t, winner.Ping(ctx).Err())
		revision := r.Revision
		if newer {
			revision = "newer"
		}
		type result struct {
			client *redis.Client
			err    error
		}
		done := make(chan result, 1)
		go func() { c, e := p.client(ctx, r); done <- result{c, e} }()
		select {
		case <-v.entered:
		case <-time.After(2 * time.Second):
			close(v.resume)
			winner.Close()
			t.Fatal("lookup not reached")
		}
		// Advance the registry before publishing a newer pool.
		if newer {
			next := r
			next.Revision = revision
			check(t, p.db.revise(ctx, next, r.Revision, false))
		}
		p.mu.Lock()
		p.pools[poolKey{name: r.Name}] = pool{revision, winner}
		p.mu.Unlock()
		close(v.resume)
		got := <-done
		if newer {
			if got.client != nil || !errors.Is(got.err, errConflict) {
				t.Fatal("stale client published")
			}
		} else if got.err != nil || got.client != winner {
			t.Fatal("winning pool not reused", got.err)
		}
		check(t, winner.Ping(ctx).Err())
	}
}

// Model the interval in close() after the owner stops accepting clients but
// before it closes SQLite. A late keychain result cannot resurrect the pool.
// gate:test shutdown-during-lookup
func TestShutdownDuringLookup(t *testing.T) {
	ctx := t.Context()
	v := &pausedVault{entered: make(chan struct{}), resume: make(chan struct{})}
	p := local(t, filepath.Join(t.TempDir(), "state"), v)
	r := newRecord(Connection{Name: "closing", Auth: "keychain", Prefix: "d:", Address: fixture(t, "fixture")}, "")
	check(t, p.db.insert(ctx, r, false))
	done := make(chan error, 1)
	go func() {
		c, err := p.client(ctx, r)
		if c != nil {
			c.Close()
			err = errors.New("returned a client during shutdown")
		}
		done <- err
	}()
	select {
	case <-v.entered:
	case <-time.After(2 * time.Second):
		close(v.resume)
		t.Fatal("vault lookup never started")
	}
	p.mu.Lock()
	p.closed = true
	p.pools = nil
	p.mu.Unlock()
	close(v.resume)
	select {
	case err := <-done:
		if !errors.Is(err, errConflict) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("late lookup did not finish")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pools) != 0 || len(p.lookups) != 0 {
		t.Fatal("shutdown retained a pool or lookup")
	}
}
