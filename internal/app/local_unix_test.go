//go:build darwin || linux

package app

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLocalLease(t *testing.T) {
	done := make(chan struct{})
	l := &lifetime{active: 1, idle: 30 * time.Millisecond, stop: func() { close(done) }}
	if !l.begin() {
		t.Fatal("initial lease")
	}
	l.finished()
	select {
	case <-done:
		t.Fatal("work outstanding")
	case <-time.After(60 * time.Millisecond):
	}
	l.finished()
	if !l.begin() {
		t.Fatal("reconnect")
	}
	select {
	case <-done:
		t.Fatal("stale timer")
	case <-time.After(60 * time.Millisecond):
	}
	l.finished()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("leaked service")
	}
	if l.begin() {
		t.Fatal("accepted while stopping")
	}
}

// Hold an isolated owner lock and simulate the filesystem left by a killed
// service. A mismatched socket, build or owner must never be unlinked.
func TestStaleEndpoint(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "rp-stale-")
	check(t, err)
	defer os.RemoveAll(dir)
	dir, err = privateDir(dir, false)
	check(t, err)
	lock, err := tryLock(dir, "owner.lock", true)
	check(t, err)
	if lock == nil {
		t.Fatal("no owner lock")
	}
	defer lock.Close()
	path := filepath.Join(dir, "rp.sock")
	socket, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	check(t, err)
	socket.SetUnlinkOnClose(false)
	check(t, socket.Close())
	check(t, os.Chmod(path, 0600))
	st, err := os.Lstat(path)
	check(t, err)
	saved := endpoint{Socket: st.Sys().(*syscall.Stat_t).Ino, PID: os.Getpid(), UID: os.Geteuid(), Dir: dir, Version: "0.3.0", Mode: "manual", Key: make([]byte, 32)}
	save := func(e endpoint) {
		raw, err := json.Marshal(e)
		check(t, err)
		check(t, os.WriteFile(filepath.Join(dir, "runtime.json"), raw, 0600))
	}
	for _, ver := range []string{"0.3.0", "1.0.0-rc.1", "1.0.0-rc.2", "1.0.0-rc.3", "1.0.0-rc.4", "1.0.0-rc.5", "1.0.0-rc.6", "1.0.0-rc.7", "1.0.0-rc.8", "1.0.0-rc.9", "1.0.0", "1.0.1", "1.0.2", "1.1.0", "1.1.1", "1.1.2", "1.2.0", "1.2.1", "1.2.2", "1.2.3", "1.2.4", "1.2.5", "1.2.6", "1.2.7", version} {
		e := saved
		e.Version = ver
		save(e)
		if _, err := loadEndpoint(dir, false); (err == nil) != (ver == version) {
			t.Fatal("live version check", ver)
		}
		if ok, err := staleSocket(dir); !ok || err != nil {
			t.Fatal("stale record rejected", ver, err)
		}
	}
	for _, change := range []func(*endpoint){
		func(e *endpoint) { e.Socket++ }, func(e *endpoint) { e.UID++ }, func(e *endpoint) { e.Dir += "-other" },
		func(e *endpoint) { e.Version = "unknown" }, func(e *endpoint) { e.Key = nil },
	} {
		e := saved
		change(&e)
		save(e)
		if ok, err := staleSocket(dir); ok || err != errIdentity {
			t.Fatal("unverified stale record accepted")
		}
	}
	check(t, lock.Close())
	if h, err := diagnose(dir); h.State != "unverified" || err != errIdentity {
		t.Fatal(h, err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("unverified socket removed")
	}
}
