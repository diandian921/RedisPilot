//go:build darwin || linux

package app

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gate:test storage-boundaries
func TestStorageBoundaries(t *testing.T) {
	for _, kind := range []string{"notDir", "public", "mode", "symlink", "corrupt", "future", "partial"} {
		t.Run(kind, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			file := filepath.Join(dir, "redispilot.db")
			if kind != "notDir" {
				check(t, os.Mkdir(dir, 0700))
			}
			switch kind {
			case "notDir":
				check(t, os.WriteFile(dir, []byte("preserve"), 0600))
			case "public":
				check(t, os.Chmod(dir, 0755))
			case "mode":
				check(t, os.WriteFile(file, nil, 0600))
				check(t, os.Chmod(file, 0644))
			case "symlink":
				target := filepath.Join(dir, "target")
				check(t, os.WriteFile(target, nil, 0600))
				check(t, os.Symlink(target, file))
			case "corrupt":
				check(t, os.WriteFile(file, []byte("not a database"), 0600))
			case "future", "partial":
				check(t, os.WriteFile(file, nil, 0600))
				db, err := sql.Open("sqlite", file)
				check(t, err)
				if kind == "future" {
					_, err = db.Exec("PRAGMA user_version=9")
				} else {
					_, err = db.Exec("CREATE TABLE connections(name TEXT,access TEXT); INSERT INTO connections VALUES('old','read-only')")
				}
				check(t, err)
				check(t, db.Close())
			}
			p, err := openPilot(dir, nil)
			if err == nil {
				p.close()
				t.Fatal("accepted unsafe state")
			}
			if kind == "future" && !strings.Contains(err.Error(), "unsupported database version") {
				t.Fatal(err)
			}
			if kind == "partial" || kind == "future" {
				db, e := sql.Open("sqlite", file)
				check(t, e)
				defer db.Close()
				var version int
				check(t, db.QueryRow("PRAGMA user_version").Scan(&version))
				if kind == "future" && version != 9 {
					t.Fatal("downgraded future database")
				}
				if kind == "partial" {
					var name, access string
					check(t, db.QueryRow("SELECT * FROM connections").Scan(&name, &access))
					if version != 0 || name != "old" || access != locked {
						t.Fatal("partial migration persisted")
					}
				}
			}
		})
	}
}

// gate:test registry-failures
func TestRegistryFailures(t *testing.T) {
	ctx := t.Context()
	s, err := openStore(filepath.Join(t.TempDir(), "state"))
	check(t, err)
	defer s.Close()
	r := newRecord(Connection{Name: "test", Prefix: "d:", Address: "127.0.0.1:6380", Auth: "none"}, "")
	invalid := r
	invalid.Access = "write"
	if !errors.Is(s.insert(ctx, invalid, false), errInvalid) {
		t.Fatal("pre-authorized entry")
	}
	invalid = r
	invalid.Prefix = ""
	if !errors.Is(s.insert(ctx, invalid, false), errInvalid) || !errors.Is(s.revise(ctx, invalid, r.Revision, false), errInvalid) {
		t.Fatal("invalid prefix persisted")
	}
	check(t, s.insert(ctx, r, false))
	_, err = s.Exec("UPDATE connections SET prefix=''")
	check(t, err)
	if _, err = s.list(ctx, false); !errors.Is(err, errInvalid) {
		t.Fatal("invalid row returned", err)
	}
	check(t, s.DB.Close())
	if migrateAccess(s.DB) == nil || s.insert(ctx, r, false) == nil {
		t.Fatal("masked closed database")
	}
}
