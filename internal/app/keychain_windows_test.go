//go:build windows && keychaintest

package app

import (
	"errors"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

// Only run with the explicit integration tag on a disposable Windows profile.
func TestWindowsCredentialManager(t *testing.T) {
	v := systemVault{}
	id, value := uuid.NewString(), uuid.NewString()
	check(t, v.put(id, value))
	t.Cleanup(func() { _ = v.remove(id) })
	got, err := v.get(id)
	check(t, err)
	if got != value {
		t.Fatal("credential round trip failed")
	}
	check(t, v.remove(id))
	if _, err = v.get(id); !errors.Is(err, errSecret) {
		t.Fatal("credential still present")
	}
}

func TestWindowsPrivateState(t *testing.T) {
	u, err := user.Current()
	check(t, err)
	dir := filepath.Join(t.TempDir(), "private state")
	check(t, os.Mkdir(dir, 0700))
	// Elevated runners can assign Administrators as the default owner.
	// Prepare an explicitly user-owned fixture without changing the runner
	// token, shared directories, or the application's ACL requirements.
	setACL := func(path string, args ...string) {
		t.Helper()
		data, err := exec.Command("icacls", append([]string{path}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("prepare test ACL: %s: %v", data, err)
		}
	}
	sid := "*" + u.Uid
	setACL(dir, "/inheritance:r", "/grant:r", sid+":(OI)(CI)F")
	setACL(dir, "/setowner", sid)
	file := filepath.Join(dir, "redispilot.db")
	check(t, os.WriteFile(file, nil, 0600))
	setACL(file, "/setowner", sid)
	// A shared read grant must still prevent opening the database.
	setACL(file, "/grant", "*S-1-1-0:R")
	if db, err := openStore(dir); err == nil {
		db.Close()
		t.Fatal("accepted a shared database")
	}
	setACL(file, "/remove:g", "*S-1-1-0")
	db, e := openStore(dir)
	check(t, e)
	defer db.Close()
	rows, e := db.list(t.Context(), false)
	check(t, e)
	if len(rows) != 0 {
		t.Fatal("unexpected state")
	}
}
