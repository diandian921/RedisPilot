package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"
)

var tokenA = strings.Repeat("a", 64)
var tokenB = strings.Repeat("b", 64)
var tokenC = strings.Repeat("c", 64)
var tokenD = strings.Repeat("d", 64)

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(req)
}
func testService(t *testing.T, p *pilot, d deployment) (*httptest.Server, *sharedHTTP) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "clients")
	check(t, os.WriteFile(file, []byte("mac manager "+tokenA+"\ncontainer reader "+tokenB+"\nwriter operator "+tokenC+"\nsecondary operator "+tokenD+"\n"), 0600))
	srv := httptest.NewUnstartedServer(nil)
	bound := srv.Listener.Addr().String()
	h, err := newSharedHTTP(p, d, httpConfig{clients: file, listen: bound}, bound)
	check(t, err)
	srv.Config.Handler = h
	srv.Start()
	t.Cleanup(func() { h.close(); srv.Close() })
	return srv, h
}
func httpClient(t *testing.T, url, token string) *mcp.ClientSession {
	return connectHTTP(t, url, bearerTransport{token}, nil)
}
func connectHTTP(t *testing.T, url string, transport http.RoundTripper, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "shared-test", Version: "1"}, opts)
	httpClient := &http.Client{Transport: transport}
	s, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url + "/mcp", HTTPClient: httpClient, MaxRetries: -1, DisableStandaloneSSE: true}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	check(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}
func TestHTTPConfig(t *testing.T) {
	for _, c := range []httpConfig{
		{listen: "0.0.0.0:1234"}, {listen: "[::ffff:0.0.0.0]:1234", cert: "c", key: "k"}, {listen: "[::]:1234", cert: "c", key: "k"}, {listen: "192.0.2.1:8080"},
		{listen: "127.0.0.1:1", host: "other"}, {listen: "127.0.0.1:1", key: "k"},
		{listen: "127.0.0.1:1", cert: "c", key: "k", host: "a/b"},
	} {
		if c.validate() == nil {
			t.Fatal(c)
		}
	}
	for _, c := range []httpConfig{{listen: "[::1]:1"}, {listen: "192.0.2.1:443", cert: "cert", key: "key", host: "test.local"}} {
		check(t, c.validate())
	}
	file := filepath.Join(t.TempDir(), "clients")
	for _, invalid := range []string{"", "m reader weak", "a other " + tokenA, "a reader " + tokenA + "\na reader " + tokenB, "a reader " + tokenA + "\nb admin " + tokenA} {
		check(t, os.WriteFile(file, []byte(invalid), 0600))
		if _, err := loadClients(file); !errors.Is(err, errClients) {
			t.Fatal("bad client file accepted")
		}
	}
	check(t, os.WriteFile(file, []byte("a reader "+tokenA), 0600))
	check(t, os.Chmod(file, 0644))
	if _, err := loadClients(file); err == nil {
		t.Fatal("public token file accepted")
	}
}

// gate:test httpaccess-and-sessions
func TestHTTPAccessAndSessions(t *testing.T) {
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	srv, h := testService(t, p, deployment{manage: true})
	for _, tc := range []struct {
		token, origin, host string
		want                int
	}{
		{"", "", "", 401}, {"bad", "", "", 401}, {tokenA, "null", "", 403}, {tokenA, "http://other.invalid", "", 403}, {tokenA, "", "other.invalid", 403},
	} {
		r := httptest.NewRequest("POST", srv.URL+"/mcp", nil)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if tc.host != "" {
			r.Host = tc.host
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, r)
		if out.Code != tc.want || strings.Contains(out.Body.String(), tokenA) {
			t.Fatal(tc.want, out.Code)
		}
	}
	for _, cl := range h.clients {
		for range cl.server.Sessions() {
			t.Fatal("invalid request reached MCP")
		}
	}
	if len(p.pools) != 0 {
		t.Fatal("invalid request reached Redis")
	}
	a := httpClient(t, srv.URL, tokenA)
	if a.ID() == "" {
		t.Fatal("expected stateful session")
	}
	r := httptest.NewRequest("DELETE", srv.URL+"/mcp", nil)
	r.Header.Set("Authorization", "Bearer "+tokenB)
	r.Header.Set("Mcp-Session-Id", a.ID())
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code != 403 {
		t.Fatal("cross-client session", out.Code)
	}
	check(t, call(t.Context(), a, "list_connections", struct{}{}, &Listing{}))
}
func TestHTTPSharedLifecycle(t *testing.T) {
	ctx := t.Context()
	addr := fixture(t, "")
	redisOne := seed(t, addr, 1, "")
	check(t, redisOne.Set(ctx, "d:key", strings.Repeat("a", chunk+1), time.Minute).Err())
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	r := newRecord(Connection{Name: "demo", DB: 1, Address: addr, Prefix: "d:", Auth: "none"}, "")
	_, err := p.create(ctx, r, "", true)
	check(t, err)
	srv, _ := testService(t, p, deployment{manage: true, writeID: r.ID, deleteID: r.ID, interactive: true})
	a, b, c := httpClient(t, srv.URL, tokenA), httpClient(t, srv.URL, tokenB), httpClient(t, srv.URL, tokenC)
	for client, count := range map[*mcp.ClientSession]int{a: 7, b: 4, c: 6} {
		ls, err := client.ListTools(ctx, nil)
		check(t, err)
		if len(ls.Tools) != count {
			t.Fatal("tools", len(ls.Tools), count)
		}
	}
	var list Listing
	check(t, call(ctx, b, "list_connections", struct{}{}, &list))
	if len(list.Approved) != 0 || len(list.Connections) != 0 {
		t.Fatal("unapproved target leaked")
	}
	var saved Connection
	check(t, call(ctx, a, "add_connection", Identity{r.Name, r.Revision}, &saved))
	check(t, call(ctx, b, "list_connections", struct{}{}, &list))
	if len(list.Connections) != 1 || list.Connections[0].DB != 1 || list.Connections[0].DeleteMode != "" || list.Connections[0].Address != "" {
		t.Fatal(list)
	}
	in := Read{KeyInput: KeyInput{r.Name, "d:key"}}
	var page Page
	check(t, call(ctx, a, "read", in, &page))
	if page.Cursor == "" {
		t.Fatal("expected cursor")
	}
	swapped := in
	swapped.Cursor = page.Cursor
	if call(ctx, b, "read", swapped, &Page{}) == nil {
		t.Fatal("shared cursor")
	}
	check(t, call(ctx, b, "read", in, &Page{}))
	if n := liveRedisClients(t, redisOne); n != 2 {
		t.Fatal("reader and manager should share one data connection plus fixture", n)
	}
	check(t, call(ctx, c, "read", in, &Page{}))
	if n := liveRedisClients(t, redisOne); n != 3 {
		t.Fatal("operator should use separate pool", n)
	}
	id := Identity{saved.Name, saved.Revision}
	if call(ctx, c, "delete", Delete{id, "d:key"}, &MutationResult{}) == nil {
		t.Fatal("missing approval accepted")
	}
	if call(ctx, b, "remove_connection", id, &Connection{}) == nil {
		t.Fatal("reader managed connection")
	}
	check(t, a.Close())
	check(t, call(ctx, b, "read", in, &Page{}))
	a = httpClient(t, srv.URL, tokenA)
	check(t, call(ctx, a, "remove_connection", id, &Connection{}))
	if call(ctx, b, "read", in, &Page{}) == nil || call(ctx, c, "read", in, &Page{}) == nil {
		t.Fatal("served after revocation")
	}
	if n := liveRedisClients(t, redisOne); n != 1 {
		t.Fatal("stale Redis connections", n)
	}
	if redisOne.Exists(ctx, "d:key").Val() != 1 {
		t.Fatal("cache deleted")
	}
}
func liveRedisClients(t *testing.T, c *redis.Client) int {
	s, err := c.ClientList(t.Context()).Result()
	check(t, err)
	return len(strings.Split(strings.TrimSpace(s), "\n"))
}
func TestHTTPRotateAndRestart(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	addr := fixture(t, "synthetic-a")
	c := seed(t, addr, 0, "synthetic-a")
	check(t, c.Set(ctx, "d:key", "expected", time.Minute).Err())
	vault := &testVault{values: map[string]string{}}
	owner := local(t, dir, vault)
	r := newRecord(Connection{Name: "demo", Address: addr, Prefix: "d:", Auth: "keychain"}, "")
	_, err := owner.create(ctx, r, "synthetic-a", false)
	check(t, err)
	data := KeyInput{r.Name, "d:key"}
	read := func(s *mcp.ClientSession) {
		var out Page
		check(t, call(ctx, s, "read", data, &out))
		if out.Value == nil || *out.Value != "expected" {
			t.Fatal("wrong Redis after rotation")
		}
	}
	srv, h := testService(t, owner, deployment{writeID: r.ID})
	b := httpClient(t, srv.URL, tokenB)
	read(b)
	read(httpClient(t, srv.URL, tokenC))
	if liveRedisClients(t, c) != 3 {
		t.Fatal("expected two scopes")
	}
	check(t, c.ConfigSet(ctx, "requirepass", "synthetic-b").Err())
	admin := local(t, dir, vault)
	updated, err := admin.rotate(ctx, Identity{r.Name, r.Revision}, "synthetic-b")
	check(t, err)
	read(b)
	owner.mu.Lock()
	revision := owner.pools[poolKey{name: r.Name}].revision
	if len(owner.pools) != 1 {
		t.Error("stale privileged pool after rotation")
	}
	owner.mu.Unlock()
	if revision != updated.Revision {
		t.Fatal("pool not refreshed")
	}
	h.close()
	srv.Close()
	owner.close()
	next := local(t, dir, vault)
	fresh, _ := testService(t, next, deployment{})
	req := httptest.NewRequest("DELETE", fresh.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+tokenB)
	req.Header.Set("Mcp-Session-Id", b.ID())
	w := httptest.NewRecorder()
	fresh.Config.Handler.ServeHTTP(w, req)
	if w.Code != 404 {
		t.Fatalf("stale session response %d", w.Code)
	}
	read(httpClient(t, fresh.URL, tokenB))
}

// gate:test httpdistinct-approvals
func TestHTTPDistinctApprovals(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	srv, _ := testService(t, p, d)
	check(t, c.Set(ctx, "d:one", "initial", time.Minute).Err())
	var oldCode atomic.Value
	var forms atomic.Int32
	client := func(token string, first bool) *mcp.ClientSession {
		return connectHTTP(t, srv.URL, bearerTransport{token}, &mcp.ClientOptions{ElicitationHandler: func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			forms.Add(1)
			if first {
				match := regexp.MustCompile("type ([a-f0-9]{8})[.]").FindStringSubmatch(req.Params.Message)
				if len(match) != 2 || !strings.Contains(req.Params.Message, r.ID) {
					return nil, errInvalid
				}
				oldCode.Store(match[1])
			}
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": oldCode.Load()}}, nil
		}})
	}
	a, b := client(tokenC, true), client(tokenD, false)
	request := Delete{Identity{r.Name, r.Revision}, "d:one"}
	check(t, call(ctx, a, "delete", request, &MutationResult{}))
	if c.Exists(ctx, "d:one").Val() != 0 {
		t.Fatal("first approval not applied")
	}
	check(t, c.Set(ctx, "d:one", "replacement", time.Minute).Err())
	if call(ctx, b, "delete", request, &MutationResult{}) == nil || forms.Load() != 2 || c.Get(ctx, "d:one").Val() != "replacement" {
		t.Fatal("cross-identity approval")
	}
}

type interruptedTransport struct {
	bearerTransport
	interrupt atomic.Bool
}

func (rt *interruptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := rt.bearerTransport.RoundTrip(req)
	if err == nil && req.Method == "POST" && rt.interrupt.CompareAndSwap(true, false) {
		// The server has sent the response, but the client loses the entire body.
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return nil, io.ErrUnexpectedEOF
	}
	return res, err
}

// gate:test httplost-mutation-response
func TestHTTPLostMutationResponse(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	check(t, c.Set(ctx, "d:one", "original", time.Minute).Err())
	saved, err := p.changeAccess(ctx, d, AccessChange{Identity{r.Name, r.Revision}, "delete"}, func(context.Context, string) bool { return true })
	check(t, err)
	srv, _ := testService(t, p, d)
	rt := &interruptedTransport{bearerTransport: bearerTransport{tokenC}}
	s := connectHTTP(t, srv.URL, rt, nil)
	rt.interrupt.Store(true)
	err = call(ctx, s, "delete", Delete{Identity{saved.Name, saved.Revision}, "d:one"}, &MutationResult{})
	if err == nil || c.Exists(ctx, "d:one").Val() != 0 {
		t.Fatal("expected ambiguous result after execution")
	}
	replacement := httpClient(t, srv.URL, tokenC)
	var result Page
	check(t, call(ctx, replacement, "inspect", KeyInput{r.Name, "d:one"}, &result))
	if result.Type != "none" {
		t.Fatal("unexpected key after reconnect")
	}
	stats, err := c.Info(ctx, "commandstats").Result()
	check(t, err)
	if !strings.Contains(stats, "cmdstat_del:calls=1,") {
		t.Fatal("expected exactly one DEL")
	}
}

// gate:test httpaccounts-and-db
func TestHTTPAccountsAndDB(t *testing.T) {
	ctx := t.Context()
	addr := fixture(t, "")
	db0, db1 := seed(t, addr, 0, ""), seed(t, addr, 1, "")
	check(t, db0.Set(ctx, "d:key", "zero", time.Minute).Err())
	check(t, db1.Set(ctx, "d:key", "one", time.Minute).Err())
	t.Setenv("REDISPILOT_SECRET_TEST", "synthetic")
	for _, user := range []string{"fullreader", "metadata"} {
		check(t, db0.Do(ctx, "ACL", "SETUSER", user, "reset", "on", ">synthetic", "~d:*", "+@connection", "+type", "+getrange").Err())
	}
	check(t, db0.Do(ctx, "ACL", "SETUSER", "metadata", "-getrange").Err())
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	srv, _ := testService(t, p, deployment{manage: true})
	manager := httpClient(t, srv.URL, tokenA)
	err := call(ctx, manager, "add_connection", Identity{"missing", "unknown"}, &Connection{})
	if err == nil || !strings.Contains(err.Error(), "trusted CLI") {
		t.Fatalf("missing host approval guidance: %v", err)
	}
	var list Listing
	check(t, call(ctx, manager, "list_connections", struct{}{}, &list))
	if len(list.Connections)+len(list.Approved) != 0 {
		t.Fatal("unapproved import")
	}
	reader := httpClient(t, srv.URL, tokenB)
	for _, tc := range []struct {
		name, user string
		db         int
		want       string
	}{
		{"first", "fullreader", 0, "zero"}, {"second", "fullreader", 1, "one"}, {"restricted", "metadata", 1, ""},
	} {
		r := newRecord(Connection{Name: tc.name, DB: tc.db, Username: tc.user, Address: addr, Prefix: "d:", Auth: "env"}, "REDISPILOT_SECRET_TEST")
		_, err := p.create(ctx, r, "", false)
		check(t, err)
		var out Page
		err = call(ctx, reader, "read", KeyInput{tc.name, "d:key"}, &out)
		if tc.want == "" {
			if err == nil || out.Value != nil {
				t.Fatal("ACL isolation lost")
			}
		} else {
			check(t, err)
			if out.Value == nil || *out.Value != tc.want {
				t.Fatal("DB isolation lost")
			}
		}
	}
	clients, err := db0.ClientList(ctx).Result()
	check(t, err)
	for _, pair := range []string{"db=0 .*user=fullreader ", "db=1 .*user=fullreader ", "db=1 .*user=metadata "} {
		if !regexp.MustCompile(pair).MatchString(clients) {
			t.Fatal("missing Redis connection", pair)
		}
	}
}
