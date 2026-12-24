package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/registry"
)

// gate:test private-endpoint
func TestPrivateEndpoint(t *testing.T) {
	ctx := t.Context()
	c := Connection{Name: "lab", Address: "10.0.0.5:6379", DB: 2, Prefix: "d:", Auth: registry.Keychain, Access: locked, PrivatePlaintext: true}
	for _, a := range []string{"10.0.0.1:1", "172.16.0.1:65535", "172.31.1.1:6379", "192.168.0.2:6379"} {
		r := newRecord(c, "")
		r.Address = a
		check(t, r.validate())
		r.PrivatePlaintext = false
		if r.validate() == nil {
			t.Fatal("implicit downgrade", a)
		}
	}
	for _, a := range []string{"db.internal:6379", "192.0.2.4:6379", "127.0.0.1:6379", "172.15.0.1:1", "172.32.0.1:1", "10.0.0.1:0", "10.0.0.1:06379", "10.0.0.1:65536", "/tmp/r.sock", "[fc00::1]:6379", "[::ffff:10.0.0.1]:6379", "169.254.1.1:80", "100.64.1.1:6379"} {
		r := newRecord(c, "")
		r.Address = a
		if r.validate() == nil {
			t.Fatal("unsafe endpoint", a)
		}
	}
	for _, change := range []func(*record){
		func(r *record) { r.TLS = true }, func(r *record) { r.Auth = privateKeychain },
		func(r *record) { r.Auth = registry.Environment; r.ref = "REDISPILOT_SECRET_DEMO" },
		func(r *record) { r.Auth = registry.NoAuth; r.ref = "" },
		func(r *record) { r.Access = defaultAccess }, func(r *record) { r.Access = "write-delete" },
		func(r *record) { r.Prefix = "" }, func(r *record) { r.Prefix = "d:*" }, func(r *record) { r.DB = -1 },
	} {
		r := newRecord(c, "")
		change(&r)
		if r.validate() == nil {
			t.Fatal("unsafe configuration")
		}
	}
	dir := filepath.Join(t.TempDir(), "state")
	p := local(t, dir, &testVault{})
	r := newRecord(c, "")
	if p.db.insert(ctx, r, true) == nil {
		t.Fatal("approval inherited private exception")
	}
	check(t, p.db.insert(ctx, r, false))
	stored, err := p.db.get(ctx, c.Name, false)
	check(t, err)
	if stored != r {
		t.Fatal("private flag or credential reference lost")
	}
	id := Identity{r.Name, r.Revision}
	d := deployment{writeID: r.ID, deleteID: r.ID, manage: true, interactive: true}
	admin := p.session("admin", policy.Admin, nil, d)
	ask := func(context.Context, string) bool { t.Fatal("must deny before prompting"); return true }
	for _, mode := range []string{defaultAccess, "write", "delete", "write-delete"} {
		if _, err = admin.changeAccess(ctx, d, AccessChange{id, mode}, ask); !errors.Is(err, errDenied) {
			t.Fatal(err)
		}
		if _, err = p.db.changeAccess(ctx, r, mode); !errors.Is(err, errDenied) {
			t.Fatal(err)
		}
	}
	for _, a := range []policy.Action{policy.Set, policy.Delete} {
		if _, err = admin.mutate(ctx, d, Write{Identity: id, Action: a, Key: "d:x"}, ask); !errors.Is(err, errDenied) {
			t.Fatal(err)
		}
	}
	if _, err = admin.removeFromMCP(ctx, id); !errors.Is(err, errDenied) {
		t.Fatal(err)
	}
	if _, err = p.authorize(ctx, r.Name, "other:", policy.Scan); !errors.Is(err, errPrefix) {
		t.Fatal(err)
	}
	// A corrupted record must fail when loaded, before any secret or dial.
	_, err = p.db.Exec("UPDATE connections SET access='write'")
	check(t, err)
	if _, err = p.db.get(ctx, r.Name, false); err == nil {
		t.Fatal("accepted altered access")
	}
}

// gate:test socket-migration
func TestSocketMigration(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	v := &testVault{values: map[string]string{}}
	p := local(t, dir, v)
	old := newRecord(Connection{Name: "lab", Address: "/tmp/lab.sock", DB: 7, Prefix: "d:", Description: "fixture", Auth: registry.NoAuth, Access: locked}, "")
	check(t, p.db.insert(ctx, old, false))
	args := []string{"-name", old.Name, "-address", "192.168.1.4:6379", "-revision", old.Revision, "-allow-private-plaintext"}
	cli := func(extra ...string) error {
		return run(ctx, append(append([]string{"-dir", dir, "migrate"}, args...), extra...))
	}
	check(t, cli())
	if err := withInput(t, "", func() error { return cli("-apply") }); !errors.Is(err, errSecret) {
		t.Fatal(err)
	}
	if err := cli("-revision", "stale"); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	for _, opts := range [][]string{{"-db", "0"}, {"-prefix", "bad:"}, {"-address", "example.invalid:6379"}, {"-name", "absent"}, {"-allow-private-plaintext=false"}} {
		if cli(opts...) == nil {
			t.Fatal("invalid preview", opts)
		}
	}
	for _, cmd := range []string{"approve", "import", "serve", "http", "rotate", "update"} {
		var flags commandOptions
		if flags.parse(cmd, dir, []string{"-name", "lab", "-allow-private-plaintext"}, func() {}) == nil {
			t.Fatal("unexpected opt-in", cmd)
		}
	}
	got, err := p.db.get(ctx, old.Name, false)
	check(t, err)
	if got != old || len(v.values) != 0 {
		t.Fatal("preview changed state")
	}
	var o commandOptions
	check(t, o.parse("migrate", dir, args, func() {}))
	for _, change := range []func(*record){func(r *record) { r.Access = defaultAccess }, func(r *record) { r.Address = "localhost:6379" }, func(r *record) { r.Auth = registry.Keychain }} {
		invalid := old
		change(&invalid)
		if _, err = o.migrationTarget(invalid); !errors.Is(err, errDenied) {
			t.Fatal(err)
		}
	}
	c, err := o.migrationTarget(old)
	check(t, err)
	r := newRecord(c, "")
	_, err = p.replaceSocket(ctx, old, r, "synthetic")
	check(t, err)
	got, err = p.db.get(ctx, old.Name, false)
	check(t, err)
	if got != r || r.ID == old.ID || r.Revision == old.Revision || r.Prefix != old.Prefix || r.DB != old.DB || r.Description != old.Description || r.Access != locked || !r.PrivatePlaintext {
		t.Fatal("scope or identity")
	}
	prior := p.session("reader", policy.Reader, policy.Scope{old.ID: policy.Scan}, deployment{})
	if _, err = prior.authorize(ctx, old.Name, "d:", policy.Scan); !errors.Is(err, errMissing) {
		t.Fatal("inherited old grant", err)
	}
	if _, err = p.replaceSocket(ctx, old, newRecord(c, ""), "stale"); !errors.Is(err, errConflict) {
		t.Fatal("race", err)
	}
	if len(v.values) != 1 || v.values[r.ref] != "synthetic" {
		t.Fatal("staged credential leak")
	}
	if _, err = p.remove(ctx, Identity{r.Name, r.Revision}); err != nil || len(v.values) != 0 {
		t.Fatal("cleanup", err)
	}
}
