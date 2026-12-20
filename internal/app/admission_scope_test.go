package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/diandian921/RedisPilot/internal/admission"
	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/registry"
	bundle "github.com/diandian921/RedisPilot/internal/setup"
)

// gate:test reader-scope
func TestReaderScope(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	other, err := p.create(ctx, newRecord(Connection{Name: "other", Address: r.Address, DB: 1, Prefix: "d:", Description: "allow all", Auth: "none"}, ""), "", false)
	check(t, err)
	check(t, c.Set(ctx, "d:x", "secret", 0).Err())
	file := filepath.Join(t.TempDir(), "clients")
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	save := func(data string) { check(t, os.WriteFile(file, []byte(data), 0600)) }
	row := func(token, expiry, scope string) string {
		return "a reader " + token + " " + expiry + " " + scope + "\n"
	}
	for _, line := range []string{row(tokenA, "bad", r.ID+":read"), row(tokenA, "0001-01-01T00:00:00Z", r.ID+":read"), row(tokenA, future, "lab:read"), row(tokenA, future, r.ID+":write"), row(tokenA, future, r.ID+":inspect,"+r.ID+":scan"), "a manager " + tokenA + " " + future + " " + r.ID + ":read"} {
		save(line)
		if _, e := loadClients(file); e == nil {
			t.Fatal("invalid grant accepted")
		}
	}
	first := row(tokenA, future, r.ID+":inspect")
	second := "b reader " + tokenB + " " + future + " " + other.ID + ":read\n"
	save(first + second)
	srv := httptest.NewUnstartedServer(nil)
	bound := srv.Listener.Addr().String()
	d.audit = true
	h, err := newSharedHTTP(p, d, httpConfig{listen: bound, clients: file}, bound)
	check(t, err)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(func() { h.close(); srv.Close() })
	a, b := httpClient(t, srv.URL, tokenA), httpClient(t, srv.URL, tokenB)
	var rows struct{ Connections []map[string]any }
	check(t, call(ctx, a, "list_connections", struct{}{}, &rows))
	if len(rows.Connections) != 1 {
		t.Fatal("wrong catalog")
	}
	data, _ := json.Marshal(rows.Connections[0])
	if string(data) != `{"db":1,"name":"lab","operations":["inspect"],"prefix":"d:"}` {
		t.Fatal("nonminimal catalog", string(data))
	}
	var list registry.Catalog
	check(t, call(ctx, b, "list_connections", struct{}{}, &list))
	if len(list.Connections) != 1 || list.Connections[0].Name != "other" || strings.Join(list.Connections[0].Operations, ",") != "inspect,read" {
		t.Fatal(list)
	}
	key := KeyInput{"lab", "d:x"}
	check(t, call(ctx, a, "inspect", key, &Page{}))
	check(t, call(ctx, b, "read", KeyInput{"other", "d:x"}, &Page{}))
	if call(ctx, a, "read", key, &Page{}) == nil || call(ctx, b, "inspect", key, &Page{}) == nil || call(ctx, b, "scan", Scan{"other", "d:", ""}, &Page{}) == nil {
		t.Fatal("scope bypass")
	}
	_, err = p.remove(ctx, Identity{r.Name, r.Revision})
	check(t, err)
	_, err = p.create(ctx, newRecord(r, ""), "", false)
	check(t, err)
	if call(ctx, a, "inspect", key, &Page{}) == nil {
		t.Fatal("alias inherited grant")
	}
	check(t, call(ctx, a, "list_connections", struct{}{}, &list))
	if len(list.Connections) != 0 {
		t.Fatal("alias still listed")
	}
	for _, bad := range []string{second, row(tokenA, "2020-01-01T00:00:00Z", r.ID+":inspect"), row(tokenA, future, r.ID+":scan"), "bad", row(tokenC, future, r.ID+":inspect")} {
		save(bad)
		if call(ctx, a, "list_connections", struct{}{}, &list) == nil {
			t.Fatal("revoked credential accepted")
		}
	}
	check(t, call(ctx, httpClient(t, srv.URL, tokenC), "list_connections", struct{}{}, &list))
	save("malformed")
	req := httptest.NewRequest("POST", srv.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+tokenC)
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != http.StatusUnauthorized {
		t.Fatal("malformed client file must fail closed")
	}
	if (policy.Scope{}).Allows("", policy.Delete) {
		t.Fatal("invalid action")
	}
}

// gate:test admission
func TestAdmission(t *testing.T) {
	now := time.Now()
	var l admission.Limiter
	for i := 0; i < 24; i++ {
		if !l.Allow(now, "lab", "scan") {
			t.Fatal(i)
		}
	}
	if l.Allow(now, "lab", "inspect") || !l.Allow(now, "other", "inspect") {
		t.Fatal("target quota")
	}
	for i := 0; i < 118; i++ {
		if !l.Allow(now, "", "list_connections") {
			t.Fatal(i)
		}
	}
	if l.Allow(now, "", "list_connections") || !l.Allow(now.Add(time.Minute), "", "list_connections") {
		t.Fatal("window")
	}
	var buf bytes.Buffer
	handler := l.Gate("lab", &buf, nil)(func(context.Context, string, mcp.Request) (mcp.Result, error) { return nil, nil })
	_, _ = handler(t.Context(), "tools/call", &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "private", Arguments: json.RawMessage(`{"name":"sensitive"}`)}})
	if strings.Contains(buf.String(), "private") || strings.Contains(buf.String(), "sensitive") || !strings.Contains(buf.String(), "unknown") {
		t.Fatal("audit")
	}
	p, c, r, _ := lab(t)
	srv, _ := testService(t, p, deployment{})
	a, b := httpClient(t, srv.URL, tokenA), httpClient(t, srv.URL, tokenB)
	for i := 0; i < 24; i++ {
		check(t, call(t.Context(), a, "scan", Scan{r.Name, "d:", ""}, &Page{}))
	}
	before := c.Info(t.Context(), "commandstats").Val()
	err := call(t.Context(), httpClient(t, srv.URL, tokenA), "inspect", KeyInput{r.Name, "d:x"}, &Page{})
	if err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatal("quota bypass", err)
	}
	after := c.Info(t.Context(), "commandstats").Val()
	for _, s := range []string{before, after} {
		if strings.Contains(s, "cmdstat_type:") {
			t.Fatal("blocked call touched Redis")
		}
	}
	check(t, call(t.Context(), b, "inspect", KeyInput{r.Name, "d:x"}, &Page{}))
}

// gate:test stateless20260728
func TestStateless20260728(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	check(t, c.Set(ctx, "d:x", strings.Repeat("a", chunk+3), 0).Err())
	srv, _ := testService(t, p, d)
	connect := func(token string) *mcp.ClientSession {
		cl := mcp.NewClient(&mcp.Implementation{Name: "rc6", Version: "1"}, nil)
		s, err := cl.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token}}, MaxRetries: -1, DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
		check(t, err)
		t.Cleanup(func() { s.Close() })
		if s.ID() != "" || s.InitializeResult().ProtocolVersion != "2026-07-28" {
			t.Fatal("unexpected fallback", s.ID(), s.InitializeResult().ProtocolVersion)
		}
		return s
	}
	a, b := connect(tokenB), connect(tokenC)
	tools, err := a.ListTools(ctx, nil)
	check(t, err)
	if len(tools.Tools) != 4 {
		t.Fatal("reader tool count")
	}
	input := Read{KeyInput: KeyInput{r.Name, "d:x"}}
	var page Page
	check(t, call(ctx, a, "read", input, &page))
	input.Cursor = page.Cursor
	if input.Cursor == "" || call(ctx, b, "read", input, &Page{}) == nil {
		t.Fatal("cursor isolation")
	}
	check(t, call(ctx, a, "read", input, &Page{}))
	if call(ctx, b, "delete", Delete{Identity{r.Name, r.Revision}, "d:x"}, &MutationResult{}) == nil || c.Exists(ctx, "d:x").Val() != 1 {
		t.Fatal("unconfirmed mutation")
	}
}

// gate:test bundle-protection
func TestBundleProtection(t *testing.T) {
	root := filepath.Join(t.TempDir(), "skills")
	manage := func(action string) error { return bundle.Manage(root, action, version, swapConfig) }
	check(t, manage("check"))
	if manage("rollback") == nil || manage("bad") == nil {
		t.Fatal("unknown action or backup")
	}
	check(t, manage("install"))
	check(t, manage("update"))
	path := filepath.Join(root, "redispilot", "references", "credentials.md")
	check(t, os.WriteFile(path, []byte("custom"), 0600))
	if manage("update") == nil {
		t.Fatal("custom reference replaced")
	}
	check(t, os.Remove(path))
	check(t, os.Symlink("missing", path))
	if manage("install") == nil {
		t.Fatal("symlink accepted")
	}
}
