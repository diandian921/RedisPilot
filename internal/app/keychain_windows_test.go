//go:build windows && keychaintest

package app

import (
	"errors"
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
