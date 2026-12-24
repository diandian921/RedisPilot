package app

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Non-parallel only. Exercise the entry point with isolated state and a file
// instead of the caller's terminal, including the exact bytes read by write.
func withInput(t *testing.T, value string, fn func() error) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input")
	check(t, os.WriteFile(path, []byte(value), 0600))
	f, err := os.Open(path)
	check(t, err)
	old := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = old; f.Close() }()
	return fn()
}

// gate:test cliinputs
func TestCLIInputs(t *testing.T) {
	for _, v := range []string{"", "\n", "one\ntwo", strings.Repeat("x", 4097), "ok\r\n", strings.Repeat("a", 4096)} {
		err := withInput(t, v, func() error {
			got, e := inputSecret()
			if e == nil && got != strings.TrimRight(v, "\r\n") {
				t.Fatal("unexpected bytes")
			}
			return e
		})
		valid := v == "ok\r\n" || len(v) == 4096
		if (valid && err != nil) || (!valid && !errors.Is(err, errSecret)) {
			t.Fatal("invalid secret handling", len(v), err)
		}
	}
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	cli := func(args ...string) error { return run(ctx, append([]string{"-dir", dir}, args...)) }
	if !errors.Is(cli("-h"), flag.ErrHelp) {
		t.Fatal("help")
	}
	for _, args := range [][]string{
		{"unknown"}, {"list", "extra"}, {"read", "-name", "invalid!"}, {"read", "-name", "a", "-pages", "513"}, {"scan", "-name", "a", "-pages", "0"},
		{"add", "-name", "a", "-db", "65536"}, {"approve", "-name", "a", "-auth", "keychain"}, {"test", "-name", "absent"}, {"read", "-name", "absent", "-key", "d:x"},
		{"import", "-name", "a", "-file", filepath.Join(dir, "absent")}, {"setup", "-client", "other"}, {"setup", "-bogus"},
	} {
		if cli(args...) == nil {
			t.Fatal("invalid arguments accepted", args)
		}
	}
	if e := withInput(t, "", func() error {
		return cli("add", "-name", "a", "-auth", "keychain", "-address", "/tmp/test.sock", "-prefix", "d:")
	}); !errors.Is(e, errSecret) {
		t.Fatal(e)
	}
	check(t, cli("skill", "-out", filepath.Join(t.TempDir(), "skills")))
}

// gate:test cliprotected-flow
func TestCLIProtectedFlow(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	cli := func(args ...string) error { return run(ctx, append([]string{"-dir", dir}, args...)) }
	addr := fixture(t, "fixture")
	c := seed(t, addr, 0, "fixture")
	t.Setenv("REDISPILOT_SECRET_FLOW", "fixture")
	check(t, c.Set(ctx, "d:one", "before", time.Minute).Err())
	check(t, c.HSet(ctx, "d:h", "f", "before").Err())
	check(t, cli("add", "-name", "flow", "-address", addr, "-auth", "env", "-env", "REDISPILOT_SECRET_FLOW", "-prefix", "d:", "-description", "test"))
	p := local(t, dir, nil)
	current := func() record { r, e := p.db.get(ctx, "flow", false); check(t, e); return r }
	r := current()
	for _, args := range [][]string{{"list"}, {"export"}, {"test", "-name", "flow"}, {"scan", "-name", "flow", "-prefix", "d:"}, {"inspect", "-name", "flow", "-key", "d:h"}, {"read", "-name", "flow", "-key", "d:one"}} {
		check(t, cli(args...))
	}
	if !errors.Is(cli("rotate", "-name", "flow", "-revision", "bad"), errConflict) {
		t.Fatal("stale rotation")
	}
	check(t, cli("rotate", "-name", "flow", "-revision", r.Revision))
	next := current()
	if next.Revision == r.Revision {
		t.Fatal("rotation reused revision")
	}
	check(t, cli("update", "-name", "flow", "-revision", next.Revision, "-description", "updated"))
	r = current()
	if r.Description != "updated" {
		t.Fatal("update failed")
	}
	d := deployment{manage: true, interactive: true, writeID: r.ID, deleteID: r.ID}
	access := func(v string) {
		r = current()
		_, e := p.changeAccess(ctx, d, AccessChange{Identity{r.Name, r.Revision}, v}, func(context.Context, string) bool { return true })
		check(t, e)
		r = current()
	}
	write := func(input, key string, extra ...string) error {
		return withInput(t, input, func() error {
			args := []string{"write", "-name", "flow", "-revision", r.Revision, "-allow-write", r.ID, "-key", key}
			return cli(append(args, extra...)...)
		})
	}
	del := func() error {
		return cli("delete", "-name", "flow", "-revision", r.Revision, "-allow-delete", r.ID, "-key", "d:one")
	}
	if !errors.Is(write("bad", "d:one"), errDenied) || !errors.Is(del(), errDenied) || c.Get(ctx, "d:one").Val() != "before" {
		t.Fatal("default allowed mutation")
	}
	access("write-delete")
	if !errors.Is(write(strings.Repeat("a", chunk+1), "d:one"), errInvalid) {
		t.Fatal("oversize CLI write")
	}
	check(t, write("updated\n", "d:one"))
	check(t, write("after", "d:h", "-field", "f"))
	if c.Get(ctx, "d:one").Val() != "updated\n" || c.HGet(ctx, "d:h", "f").Val() != "after" {
		t.Fatal("write lost bytes")
	}
	check(t, del())
	if c.Exists(ctx, "d:one").Val() != 0 {
		t.Fatal("granted delete failed")
	}
	access("default")
	check(t, c.Set(ctx, "d:one", "retained", time.Minute).Err())
	if !errors.Is(del(), errDenied) || !errors.Is(write("bad", "d:one"), errDenied) || c.Get(ctx, "d:one").Val() != "retained" {
		t.Fatal("revocation failed")
	}
	check(t, cli("remove", "-name", "flow", "-revision", r.Revision))
	if _, err := p.db.get(ctx, "flow", false); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
}
