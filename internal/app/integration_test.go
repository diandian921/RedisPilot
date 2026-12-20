package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// No TCP listeners, persistence, inherited Redis config or external endpoints.
func fixture(t *testing.T, password string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rp-")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "db.sock")
	cmd := exec.Command("redis-server", "-")
	cmd.Dir = dir
	config := "port 0\nunixsocket " + socket + "\nunixsocketperm 700\nsave \"\"\nappendonly no\n"
	if password != "" {
		config += "requirepass " + password + "\n"
	}
	cmd.Stdin = strings.NewReader(config)
	var log bytes.Buffer
	cmd.Stdout = &log
	cmd.Stderr = &log
	check(t, cmd.Start())
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	})
	// A socket inode can appear before Redis accepts its first command.
	// Verify the protocol and any test password before handing it to a test.
	probe := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, Password: password, Protocol: 2, DisableIdentity: true, MaxRetries: -1, DialerRetries: 1, DialTimeout: 100 * time.Millisecond, ReadTimeout: 100 * time.Millisecond, MaintNotificationsConfig: fixedEndpoint()})
	defer probe.Close()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		select {
		case <-done:
			t.Fatal("isolated redis-server failed to start", log.String())
		default:
		}
		if _, err = os.Stat(socket); err == nil && probe.Ping(t.Context()).Val() == "PONG" {
			return socket
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("redis-server startup timeout")
	return ""
}
func seed(t *testing.T, addr string, db int, password string) *redis.Client {
	c := redis.NewClient(&redis.Options{Network: "unix", Addr: addr, DB: db, Password: password, MaintNotificationsConfig: fixedEndpoint()})
	t.Cleanup(func() { c.Close() })
	return c
}
func local(t *testing.T, dir string, v vault) *pilot {
	p, err := openPilot(dir, v)
	check(t, err)
	t.Cleanup(p.close)
	return p
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--rp-test-process" {
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		Main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func process(dir string, args ...string) *exec.Cmd {
	return exec.Command(os.Args[0], append([]string{"--rp-test-process", "-dir", dir}, args...)...)
}

func session(t *testing.T, dir string, manage bool) *mcp.ClientSession {
	cmd := process(dir, "serve")
	if manage {
		cmd.Args = append(cmd.Args, "-manage")
	}
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "isolated-test", Version: "1"}, nil)
	s, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	check(t, err)
	t.Cleanup(func() { s.Close() })
	tools, err := s.ListTools(t.Context(), nil)
	check(t, err)
	want := 4
	if manage {
		want = 7
	}
	if len(tools.Tools) != want {
		t.Fatalf("got %d tools", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		switch tool.Name {
		case "read", "inspect", "scan", "list_connections":
			if !tool.Annotations.ReadOnlyHint {
				t.Fatal(tool.Name)
			}
		case "add_connection", "update_connection", "remove_connection":
			if tool.Annotations.ReadOnlyHint {
				t.Fatal(tool.Name)
			}
		default:
			t.Fatal("unexpected tool", tool.Name)
		}
	}
	return s
}
func call(ctx context.Context, s *mcp.ClientSession, tool string, input, output any) error {
	r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: input})
	if err != nil {
		return err
	}
	if r.IsError {
		return fmt.Errorf("%s: %v", tool, r.Content[0].(*mcp.TextContent).Text)
	}
	b, err := json.Marshal(r.StructuredContent)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, output)
}

// gate:test stdio-routing
func TestStdioRouting(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	a, b := fixture(t, ""), fixture(t, "")
	s := session(t, dir, true)
	var l Listing
	check(t, call(ctx, s, "list_connections", struct{}{}, &l))
	if len(l.Connections) != 0 {
		t.Fatal(l)
	}
	for _, item := range []struct {
		name, addr string
		db         int
	}{{"A0", a, 0}, {"A1", a, 1}, {"B0", b, 0}} {
		c := seed(t, item.addr, item.db, "")
		check(t, c.Set(ctx, "demo:same", item.name, 0).Err())
		for i := range 60 {
			check(t, c.Set(ctx, fmt.Sprintf("demo:%d", i), "x", 0).Err())
		}
		out, err := process(dir, "approve", "-name", item.name, "-address", item.addr, "-db", fmt.Sprint(item.db), "-prefix", "demo:", "-auth", "none").CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
	}
	check(t, call(ctx, s, "list_connections", struct{}{}, &l))
	if len(l.Approved) != 3 || len(l.Connections) != 0 {
		t.Fatal(l)
	}
	for _, r := range l.Approved {
		var saved Connection
		id := Identity{r.Name, r.Revision}
		check(t, call(ctx, s, "add_connection", id, &saved))
		if saved.Revision == id.Revision || call(ctx, s, "add_connection", id, &saved) == nil {
			t.Fatal("reused approval")
		}
	}
	check(t, s.Close())
	s = session(t, dir, false)
	check(t, call(ctx, s, "list_connections", struct{}{}, &l))
	if len(l.Connections) != 3 {
		t.Fatal(l)
	}
	var wg sync.WaitGroup
	for _, name := range []string{"A0", "A1", "B0"} {
		wg.Go(func() {
			for range 6 {
				var out Page
				err := call(ctx, s, "read", KeyInput{name, "demo:same"}, &out)
				if err != nil || out.Value == nil || *out.Value != name {
					t.Errorf("route %s: %v, %v", name, out, err)
					return
				}
			}
		})
	}
	wg.Wait()
	var first Page
	check(t, call(ctx, s, "scan", Scan{"A0", "demo:", ""}, &first))
	if !first.Truncated || len(first.Keys) > pageItems {
		t.Fatal(first)
	}
	for _, bad := range []Scan{{"A1", "demo:", first.Cursor}, {"A0", "demo:1", first.Cursor}, {"A0", "demo:", "bad"}, {"A0", "*", ""}} {
		if call(ctx, s, "scan", bad, &Page{}) == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []any{map[string]string{"key": "demo:same"}, KeyInput{"A0", "other:key"}} {
		if call(ctx, s, "read", bad, &Page{}) == nil {
			t.Fatal("scope bypass")
		}
	}
	seen := map[string]bool{}
	for i := 0; ; i++ {
		for _, key := range first.Keys {
			seen[key] = true
		}
		if !first.Truncated {
			break
		}
		if i > 30 {
			t.Fatal("pagination loop")
		}
		next := Page{}
		check(t, call(ctx, s, "scan", Scan{"A0", "demo:", first.Cursor}, &next))
		first = next
	}
	if len(seen) != 61 {
		t.Fatal("lost keys", len(seen))
	}
	manager := session(t, dir, true)
	var meta Page
	check(t, call(ctx, s, "inspect", KeyInput{"A0", "demo:same"}, &meta))
	if meta.Length == nil || *meta.Length != 2 || *meta.TTL != -1 {
		t.Fatal(meta)
	}
	if l.Connections[0].Revision != "" {
		t.Fatal("reader got revision")
	}
	check(t, call(ctx, manager, "list_connections", struct{}{}, &l))
	var revised Connection
	id := Identity{l.Connections[0].Name, l.Connections[0].Revision}
	check(t, call(ctx, manager, "update_connection", Update{id, "edited"}, &revised))
	if revised.Description != "edited" || revised.Revision == id.Revision {
		t.Fatal(revised)
	}
	check(t, call(ctx, manager, "remove_connection", Identity{revised.Name, revised.Revision}, &Connection{}))
	if call(ctx, s, "read", KeyInput{revised.Name, "demo:same"}, &Page{}) == nil {
		t.Fatal("revoked connection accessible")
	}
	if seed(t, a, 0, "").Get(ctx, "demo:same").Val() != "A0" {
		t.Fatal("removed Redis data")
	}
	t.Log("stdio restart: 18 concurrent reads across A0, A1, B0; 61 distinct keys scanned")
}

// gate:test read-limits
func TestReadLimits(t *testing.T) {
	ctx := t.Context()
	addr := fixture(t, "")
	c := seed(t, addr, 0, "")
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	r := newRecord(Connection{Name: "demo", Address: addr, Prefix: "d:", Auth: "none"}, "")
	_, err := p.create(ctx, r, "", false)
	check(t, err)
	big := strings.Repeat("x", 1024*1024+7)
	check(t, c.Set(ctx, "d:big", big, time.Minute).Err())
	check(t, c.Set(ctx, "d:empty", "", 0).Err())
	for i := range 100 {
		check(t, c.HSet(ctx, "d:hash", fmt.Sprint(i), strings.Repeat("v", 40)).Err())
	}
	in := Read{KeyInput: KeyInput{"demo", "d:big"}}
	meta, err := p.inspect(ctx, in.KeyInput)
	check(t, err)
	if *meta.Length != int64(len(big)) || *meta.TTL <= 0 || meta.Value != nil {
		t.Fatal(meta)
	}
	var got strings.Builder
	for {
		out, err := p.read(ctx, in)
		check(t, err)
		if out.Value == nil || len(*out.Value) > chunk {
			t.Fatal("chunk bound")
		}
		got.WriteString(*out.Value)
		if !out.Truncated {
			break
		}
		in.Cursor = out.Cursor
	}
	if got.String() != big {
		t.Fatal("incomplete string")
	}
	in = Read{KeyInput: KeyInput{"demo", "d:hash"}}
	fields := map[string]bool{}
	for {
		out, err := p.read(ctx, in)
		check(t, err)
		if len(out.Entries) > pageItems {
			t.Fatal("large page")
		}
		for _, e := range out.Entries {
			fields[e.Field] = true
		}
		if !out.Truncated {
			break
		}
		in.Cursor = out.Cursor
	}
	if len(fields) != 100 {
		t.Fatal("lost fields", len(fields))
	}
	in.Field = "7"
	in.Cursor = ""
	out, err := p.read(ctx, in)
	check(t, err)
	if len(out.Entries) != 1 || out.Entries[0].Field != "7" {
		t.Fatal(out)
	}
	empty, err := p.read(ctx, Read{KeyInput: KeyInput{"demo", "d:empty"}})
	check(t, err)
	if empty.Value == nil || *empty.Value != "" {
		t.Fatal(empty)
	}
	missing, err := p.read(ctx, Read{KeyInput: KeyInput{"demo", "d:missing"}})
	check(t, err)
	if missing.Type != "none" || missing.Value != nil {
		t.Fatal(missing)
	}
	check(t, c.HSet(ctx, "d:huge", "one", big).Err())
	if _, err = p.read(ctx, Read{KeyInput: KeyInput{"demo", "d:huge"}}); !errors.Is(err, errBudget) {
		t.Fatal("unbounded hash", err)
	}
}
func TestTimeout(t *testing.T) {
	path, err := os.MkdirTemp("/tmp", "rp-")
	check(t, err)
	defer os.RemoveAll(path)
	addr := filepath.Join(path, "slow.sock")
	l, err := net.Listen("unix", addr)
	check(t, err)
	defer l.Close()
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	r := newRecord(Connection{Name: "slow", Address: addr, Prefix: "d:", Auth: "none"}, "")
	check(t, p.db.insert(t.Context(), r, false))
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = p.read(ctx, Read{KeyInput: KeyInput{"slow", "d:k"}})
	elapsed := time.Since(started)
	t.Logf("150ms deadline elapsed=%v err=%v", elapsed, err)
	if elapsed > 750*time.Millisecond || elapsed < 100*time.Millisecond {
		t.Fatalf("unexpected 150ms deadline timing: %v", elapsed)
	}
	if !errors.Is(err, errTimeout) {
		t.Fatal(err)
	}
}

func TestCLI(t *testing.T) {
	const marker = "synthetic_credential_46"
	const env = "REDISPILOT_SECRET_CLI_TEST"
	t.Setenv(env, marker)
	dir := filepath.Join(t.TempDir(), "private")
	addr := fixture(t, marker)
	seedClient := seed(t, addr, 0, marker)
	check(t, seedClient.Set(t.Context(), "d:x", strings.Repeat("x", 3000), 0).Err())
	execute := func(args ...string) []byte {
		t.Helper()
		out, err := process(dir, args...).CombinedOutput()
		if bytes.Contains(out, []byte(marker)) {
			t.Fatal("secret in process output")
		}
		if err != nil {
			t.Fatal(err, string(out))
		}
		return out
	}
	var saved Connection
	check(t, json.Unmarshal(execute("add", "-name", "demo", "-address", addr, "-auth", "env", "-env", env, "-prefix", "d:"), &saved))
	execute("test", "-name", "demo")
	lines := bytes.Split(bytes.TrimSpace(execute("read", "-name", "demo", "-key", "d:x", "-pages", "2")), []byte("\n"))
	if len(lines) != 2 {
		t.Fatal("expected two pages")
	}
	execute("remove", "-name", "demo", "-revision", saved.Revision)
	if !bytes.Contains(execute("list"), []byte(`"connections":[]`)) {
		t.Fatal("failed to remove connection")
	}
}
