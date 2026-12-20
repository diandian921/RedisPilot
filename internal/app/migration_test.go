package app

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

// gate:test legacy-upgrade
func TestLegacyUpgrade(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "store")
	check(t, os.Mkdir(dir, 0700))
	file := filepath.Join(dir, "redispilot.db")
	old, err := sql.Open("sqlite", file)
	check(t, err)
	_, err = old.Exec(`CREATE TABLE connections(name TEXT PRIMARY KEY, address TEXT, db INTEGER, prefix TEXT, tls INTEGER, username TEXT, description TEXT, auth TEXT, revision TEXT, ref TEXT, approved INTEGER) STRICT;
 INSERT INTO connections VALUES ('sample','127.0.0.1:6379',1,'demo:',0,'','','none','old','',0)`)
	check(t, err)
	check(t, old.Close())
	check(t, os.Chmod(file, 0600))
	db, err := openStore(dir)
	check(t, err)
	r, err := db.get(ctx, "sample", false)
	check(t, err)
	if r.Revision != "old" || r.DB != 1 || r.ID == "" || r.Access != defaultAccess {
		t.Fatal(r)
	}
	check(t, db.Close())
	again, err := openStore(dir)
	check(t, err)
	defer again.Close()
	saved, err := again.get(ctx, "sample", false)
	check(t, err)
	if saved.ID != r.ID {
		t.Fatal("changed ID on restart")
	}
	client, err := parseClients([]byte("viewer reader " + tokenA + " 2099-01-01T00:00:00Z " + saved.ID + ":inspect"))
	check(t, err)
	if len(client) != 1 || !client[0].grants.Allows(saved.ID, "inspect") || client[0].grants.Allows(saved.ID, "read") {
		t.Fatal("migrated scope lost its ceiling")
	}
	check(t, again.drop(ctx, Identity{saved.Name, saved.Revision}))
	fresh := newRecord(Connection{Name: "sample", Address: "127.0.0.1:6380", Prefix: "demo:", Auth: "none"}, "")
	check(t, again.insert(ctx, fresh, false))
	d := deployment{writeID: r.ID, deleteID: r.ID, interactive: true}
	if client[0].grants.Allows(fresh.ID, "inspect") || d.mode(fresh.Connection, "delete") != "disabled" || d.mode(fresh.Connection, "set") != "disabled" {
		t.Fatal("new target inherited rights")
	}
}
