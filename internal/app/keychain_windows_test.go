//go:build windows && keychaintest

package app

import (
	"errors"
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
	root := t.TempDir()
	// Restrict just this freshly created test directory. Children inherit.
	data, err := exec.Command("icacls", root, "/inheritance:r", "/grant:r", "*"+u.Uid+":(OI)(CI)F").CombinedOutput()
	if err != nil {
		t.Fatal(string(data), err)
	}
	dir := filepath.Join(root, "private state")
	db, e := openStore(dir)
	check(t, e)
	defer db.Close()
	rows, e := db.list(t.Context(), false)
	check(t, e)
	if len(rows) != 0 {
		t.Fatal("unexpected state")
	}
}
