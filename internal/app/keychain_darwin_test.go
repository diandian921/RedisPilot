//go:build darwin && cgo && keychaintest

package app

import (
	"bytes"
	"errors"

	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

// Only the throwaway keychain receives a fixture. Never change the user's
// default keychain or insert a test password into the login keychain.
// gate:test temporary-keychain
func TestTemporaryKeychain(t *testing.T) {
	security := func(args ...string) []byte {
		t.Helper()
		out, err := exec.Command("/usr/bin/security", args...).CombinedOutput()
		if err != nil {
			t.Fatal(args[0], err)
		}
		return out
	}
	before := security("list-keychains", "-d", "user")
	original := security("default-keychain", "-d", "user")
	path := filepath.Join(t.TempDir(), "isolated.keychain")
	security("create-keychain", "-p", "", path)
	defer func() {
		security("delete-keychain", path)
		if !bytes.Equal(before, security("list-keychains", "-d", "user")) || !bytes.Equal(original, security("default-keychain", "-d", "user")) {
			t.Error("keychain settings changed")
		}
	}()
	security("unlock-keychain", "-p", "", path)
	id := uuid.NewString()
	const fixtureValue = "synthetic-test-only"
	v := systemVault{path: path}
	check(t, v.put(id, fixtureValue))
	security("find-generic-password", "-s", "RedisPilot", "-a", id, path)
	value, err := v.get(id)
	if err != nil || value != fixtureValue {
		t.Fatal("isolated credential unreadable", err)
	}
	check(t, v.remove(id))
	if _, err = v.get(id); !errors.Is(err, errSecret) {
		t.Fatal("fixture removal failed")
	}

	ctx := t.Context()
	addr := fixture(t, fixtureValue)
	client := seed(t, addr, 0, fixtureValue)
	p := local(t, filepath.Join(t.TempDir(), "state"), v)
	r := newRecord(Connection{Name: "managed", Address: addr, Auth: "keychain", Prefix: "test:"}, "")
	_, err = p.create(ctx, r, fixtureValue, false)
	check(t, err)
	check(t, client.ConfigSet(ctx, "requirepass", "new-synthetic").Err())
	updated, err := p.rotate(ctx, Identity{r.Name, r.Revision}, "new-synthetic")
	check(t, err)
	if _, err = v.get(r.ref); !errors.Is(err, errSecret) {
		t.Fatal("old password retained")
	}
	current, err := p.db.get(ctx, r.Name, false)
	check(t, err)
	check(t, p.probe(ctx, current, ""))
	_, err = p.remove(ctx, Identity{r.Name, updated.Revision})
	check(t, err)
	if _, err = v.get(current.ref); !errors.Is(err, errSecret) {
		t.Fatal("password retained after removal")
	}
}

// gate:test keychain-input-limits
func TestKeychainInputLimits(t *testing.T) {
	// All rejected by input validation before any native keychain request.
	v := systemVault{path: filepath.Join(t.TempDir(), "absent.keychain")}
	for _, input := range []string{"", string(bytes.Repeat([]byte("x"), 4097))} {
		if !errors.Is(v.put(uuid.NewString(), input), errSecret) {
			t.Fatal("invalid secret length")
		}
	}
	if _, err := v.get("not-a-uuid"); !errors.Is(err, errSecret) {
		t.Fatal("invalid account identifier")
	}
}
