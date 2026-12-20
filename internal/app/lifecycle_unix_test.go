//go:build darwin || linux

package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func socketDir(t *testing.T) string {
	t.Helper()
	path, e := os.MkdirTemp("/tmp", "rp-local-")
	check(t, e)
	t.Cleanup(func() { os.RemoveAll(path) })
	dir, e := privateDir(path, false)
	check(t, e)
	return dir
}

// gate:test local-handshake
func TestLocalHandshake(t *testing.T) {
	dir := socketDir(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- localCommand(ctx, dir, "local", []string{"-manage"}) }()
	until := time.Now().Add(5 * time.Second)
	for {
		h, err := diagnose(dir)
		if err == nil && h.State == "ready" {
			if h.Mode != "manual" || h.PID != os.Getpid() || h.Sessions != 0 {
				t.Fatal(h)
			}
			break
		}
		if time.Now().After(until) {
			t.Fatal("not ready", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := runLocal(ctx, dir, localOptions{}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatal(err)
	}
	if _, err := attach(ctx, dir, localOptions{}); err == nil || !strings.Contains(err.Error(), "mode mismatch") {
		t.Fatal(err)
	}
	if _, err := attach(ctx, dir, localOptions{manual: true}); !errors.Is(err, errIdentity) {
		t.Fatal("different permissions", err)
	}
	opts := localOptions{manual: true, deployment: deployment{manage: true, noSkill: true}}
	conn, err := attach(ctx, dir, opts)
	check(t, err)
	defer conn.Close()
	check(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
	check(t, json.NewEncoder(conn).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "isolated", "version": "1"}}}))
	var reply struct {
		Result struct{ ServerInfo struct{ Version string } }
	}
	check(t, json.NewDecoder(conn).Decode(&reply))
	if reply.Result.ServerInfo.Version != version {
		t.Fatal("wrong server")
	}
	h, err := diagnose(dir)
	check(t, err)
	if h.Sessions != 1 {
		t.Fatal(h)
	}
	check(t, conn.Close())
	check(t, localCommand(ctx, dir, "doctor", nil))
	cancel()
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown stalled")
	}
	if h, err = diagnose(dir); !errors.Is(err, errOffline) || h.State != "offline" {
		t.Fatal(h, err)
	}
}

// gate:test local-ownership
func TestLocalOwnership(t *testing.T) {
	ctx := t.Context()
	dir := socketDir(t)
	for _, tc := range []struct {
		cmd  string
		args []string
	}{
		{"auto", []string{"-idle", "500ms"}}, {"local", []string{"-idle", "25h"}}, {"doctor", []string{"extra"}}, {"status", []string{"-manage"}},
	} {
		if localCommand(ctx, dir, tc.cmd, tc.args) == nil {
			t.Fatal(tc.cmd)
		}
	}
	check(t, localCommand(ctx, dir, "status", nil))
	if !errors.Is(localCommand(ctx, dir, "doctor", nil), errOffline) {
		t.Fatal("offline doctor")
	}
	if !errors.Is(localCommand(ctx, dir, "auto", []string{"-manual"}), errOffline) {
		t.Fatal("unrequested launch")
	}
	lock, err := tryLock(dir, "launch.lock", true)
	check(t, err)
	if lock == nil {
		t.Fatal("missing launch lock")
	}
	short, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	_, err = attach(short, dir, localOptions{manual: true})
	check(t, lock.Close())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("lock cancellation", err)
	}
	check(t, os.Chmod(filepath.Join(dir, "launch.lock"), 0644))
	if _, err = attach(ctx, dir, localOptions{manual: true}); !errors.Is(err, errIdentity) {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rp.sock")
	check(t, os.WriteFile(path, []byte("unchanged"), 0600))
	if err = runLocal(ctx, dir, localOptions{}); !errors.Is(err, errIdentity) {
		t.Fatal(err)
	}
	if _, _, err = discover(dir, localOptions{}, checkHealth); !errors.Is(err, errIdentity) {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	check(t, err)
	if string(got) != "unchanged" {
		t.Fatal("replaced unknown socket")
	}
	check(t, os.Chmod(dir, 0755))
	if _, err = attach(ctx, dir, localOptions{manual: true}); !errors.Is(err, errIdentity) {
		t.Fatal("public state", err)
	}
	if err = runLocal(ctx, dir, localOptions{}); !errors.Is(err, errIdentity) {
		t.Fatal(err)
	}
	if _, err = privateDir(filepath.Join(socketDir(t), strings.Repeat("a", 96)), true); err == nil {
		t.Fatal("long socket path")
	}
}

// gate:test unverified-local-endpoint
func TestUnverifiedLocalEndpoint(t *testing.T) {
	ctx := t.Context()
	dir := socketDir(t)
	check(t, os.Symlink("unexpected", filepath.Join(dir, "owner.lock")))
	if !errors.Is(runLocal(ctx, dir, localOptions{}), errIdentity) {
		t.Fatal("symlink lock")
	}
	dir = socketDir(t)
	lock, err := tryLock(dir, "owner.lock", true)
	check(t, err)
	defer lock.Close()
	file := filepath.Join(dir, "runtime.json")
	for _, s := range []string{"{}", strings.Repeat("x", 4097)} {
		check(t, os.WriteFile(file, []byte(s), 0600))
		if _, e := diagnose(dir); !errors.Is(e, errIdentity) {
			t.Fatal("invalid metadata", e)
		}
	}
	e := endpoint{Dir: dir, PID: os.Getpid(), UID: os.Geteuid(), Key: make([]byte, 32), Mode: "manual", Version: version}
	meta, err := json.Marshal(e)
	check(t, err)
	check(t, os.WriteFile(file, meta, 0600))
	if _, err := diagnose(dir); !errors.Is(err, errIdentity) {
		t.Fatal("missing socket", err)
	}
	// A disconnected client must release the handler without claiming a session.
	for _, packet := range [][]byte{nil, append([]byte{99}, make([]byte, 32)...)} {
		a, b := net.Pipe()
		l := &lifetime{}
		done := make(chan struct{})
		go func() { l.handle(ctx, a, nil, e, localOptions{}); close(done) }()
		if packet != nil {
			_, err = b.Write(packet)
			check(t, err)
		}
		b.Close()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("abandoned handshake")
		}
		if l.active != 0 {
			t.Fatal("bad lease")
		}
	}
}
