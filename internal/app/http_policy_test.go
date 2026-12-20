package app

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diandian921/RedisPilot/internal/policy"
)

// gate:test httppolicy-matrix
func TestHTTPPolicyMatrix(t *testing.T) {
	d := deployment{manage: true, interactive: true, writeID: "a", deleteID: "b"}
	for _, tc := range []struct {
		role           policy.Role
		manage, mutate bool
	}{
		{"reader", false, false}, {"manager", true, false}, {"operator", false, true}, {"admin", true, true},
	} {
		limits := (principal{role: tc.role}).restrict(d)
		if limits.manage != tc.manage || limits.interactive != tc.mutate || limits.allows("a", "set") != tc.mutate || limits.allows("b", "delete") != tc.mutate {
			t.Fatal(tc.role)
		}
		if (principal{role: tc.role}).restrict(deployment{}) != (deployment{}) {
			t.Fatal("role elevated empty deployment")
		}
	}
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	path := filepath.Join(t.TempDir(), "clients")
	for _, bad := range []string{"one reader", "one admin " + strings.Repeat("x", 64)} {
		check(t, os.WriteFile(path, []byte(bad), 0600))
		if _, e := loadClients(path); !errors.Is(e, errClients) {
			t.Fatal("invalid clients", e)
		}
	}
	check(t, os.WriteFile(path, []byte("\nreader reader "+tokenA), 0600))
	config := httpConfig{listen: "127.0.0.1:443", clients: path, cert: "fixture", key: "fixture", host: "lab.invalid"}
	if _, err := newSharedHTTP(p, d, httpConfig{}, ""); err == nil {
		t.Fatal("missing listener")
	}
	if _, err := newSharedHTTP(p, d, config, "bad"); err == nil {
		t.Fatal("missing port")
	}
	h, err := newSharedHTTP(p, d, config, config.listen)
	check(t, err)
	defer h.close()
	for _, tc := range []struct {
		url, origin string
		status      int
	}{
		{"https://lab.invalid/mcp", "https://lab.invalid", 401},
		{"https://lab.invalid:443/mcp", "https://lab.invalid:443", 401},
		{"http://lab.invalid/mcp", "", 403},
		{"https://lab.invalid/mcp", "https://other.invalid", 403},
		{"https://lab.invalid/mcp?x=1", "", 404},
		{"https://lab.invalid/other", "", 404},
	} {
		req := httptest.NewRequest("POST", tc.url, nil)
		if tc.origin != "" {
			req.Header.Add("Origin", tc.origin)
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != tc.status {
			t.Fatal(tc.url, out.Code)
		}
	}
}

func TestHTTPStartup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clients")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := local(t, filepath.Join(dir, "state"), nil)
	d := deployment{}
	if serveHTTP(ctx, p, d, httpConfig{}) == nil {
		t.Fatal("empty listen")
	}
	cfg := httpConfig{listen: "127.0.0.1:0", clients: path}
	if err := serveHTTP(ctx, p, d, cfg); !errors.Is(err, errClients) {
		t.Fatal(err)
	}
	check(t, os.WriteFile(path, []byte("reader reader "+tokenA), 0600))
	taken, e := net.Listen("tcp", cfg.listen)
	check(t, e)
	defer taken.Close()
	occupied := cfg
	occupied.listen = taken.Addr().String()
	if serveHTTP(ctx, p, d, occupied) == nil {
		t.Fatal("port conflict")
	}
	invalid := cfg
	invalid.cert = path
	invalid.key = path
	if err := serveHTTP(ctx, p, d, invalid); err == nil || !strings.Contains(err.Error(), "cannot load server TLS") {
		t.Fatal(err)
	}
	// Shutdown requested before the accept loop starts must also drain cleanly.
	cancel()
	check(t, run(ctx, []string{"-dir", filepath.Join(dir, "http"), "http", "-listen", cfg.listen, "-clients", path}))
}
