package app

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The node has a valid, terminal SCAN reply. Accepting it as the full
// keyspace is the bug. Keep public CI independent of cluster bus ports.
func scanNode(t *testing.T, mode *atomic.Value, scans *atomic.Int32) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rp-mode-")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := filepath.Join(dir, "node.sock")
	ln, err := net.Listen("unix", addr)
	check(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				initialized := false
				for {
					var count int
					if _, err := fmt.Fscanf(r, "*%d\r\n", &count); err != nil || count < 1 || count > 16 {
						return
					}
					var cmd, section string
					for i := 0; i < count; i++ {
						var size int
						if _, err := fmt.Fscanf(r, "$%d\r\n", &size); err != nil || size < 0 || size > 1024 {
							return
						}
						arg := make([]byte, size+2)
						if _, err := io.ReadFull(r, arg); err != nil {
							return
						}
						if i == 1 {
							section = strings.ToLower(string(arg[:size]))
						}
						if i == 0 {
							cmd = strings.ToLower(string(arg[:size]))
						}
					}
					switch cmd {
					case "hello":
						if v := mode.Load().(string); v == "old/four" || v == "old/conflict" || v == "old/denied" {
							io.WriteString(c, "-ERR unknown command 'hello'\r\n")
							continue
						} else if strings.HasPrefix(v, "old/") {
							io.WriteString(c, "-ERR unknown command `hello`, with args beginning with: `2`, \r\n")
							continue
						}
						// Complete the client handshake first. Only the explicit
						// per-page HELLO should encounter the simulated fault.
						if !initialized {
							initialized = true
							io.WriteString(c, "*2\r\n+mode\r\n+standalone\r\n")
							continue
						}
						switch value := mode.Load().(string); value {
						case "disconnect":
							return
						case "denied":
							io.WriteString(c, "-NOPERM private-marker\r\n")
						case "trailing":
							io.WriteString(c, "-ERR unknown command 'hello' private-marker\r\n")
						case "unsupported":
							io.WriteString(c, "-ERR unknown command private-marker\r\n")
						case "missing":
							io.WriteString(c, "*0\r\n")
						default:
							fmt.Fprintf(c, "*2\r\n+mode\r\n+%s\r\n", value)
						}
					case "info":
						v := mode.Load().(string)
						if !strings.HasPrefix(v, "old/") {
							scans.Add(100)
							return
						}
						body := "redis_version:4.0.11\r\nredis_mode:standalone\r\n"
						switch section {
						case "server":
							switch v {
							case "old/five":
								body = "redis_version:5.0.5\r\nredis_mode:standalone\r\n"
							case "old/cluster":
								body = "redis_version:5.0.5\r\nredis_mode:cluster\r\n"
							case "old/sentinel":
								body = "redis_version:4.0.11\r\nredis_mode:sentinel\r\n"
							case "old/newer":
								body = "redis_version:6.0.0\r\nredis_mode:standalone\r\n"
							case "old/ambiguous":
								body += "redis_mode:standalone\r\n"
							case "old/malformed":
								body = "redis_version:5.x\r\nredis_mode:standalone\r\n"
							case "old/denied":
								io.WriteString(c, "-NOPERM private-marker\r\n")
								continue
							}
						case "cluster":
							body = "cluster_enabled:0\r\n"
							switch v {
							case "old/conflict":
								body = "cluster_enabled:1\r\n"
							case "old/duplicate":
								body += "cluster_enabled:1\r\n"
							case "old/missing":
								body = ""
							case "old/blocked":
								io.WriteString(c, "-NOPERM private-marker\r\n")
								continue
							case "old/disconnect":
								return
							}
						default:
							return
						}
						fmt.Fprintf(c, "$%d\r\n%s\r\n", len(body), body)
					case "ping":
						io.WriteString(c, "+PONG\r\n")
					case "scan":
						scans.Add(1)
						cursor := 0
						if mode.Load() == "standalone" || mode.Load() == "old/four" {
							cursor = 7
						}
						fmt.Fprintf(c, "*2\r\n$1\r\n%d\r\n*1\r\n$7\r\nd:local\r\n", cursor)
					default:
						io.WriteString(c, "-ERR unsupported command\r\n")
					}
				}
			}()
		}
	}()
	return addr
}

// gate:test cluster-scan
func TestClusterScan(t *testing.T) {
	var mode atomic.Value
	mode.Store("standalone")
	var scans atomic.Int32
	dir := filepath.Join(t.TempDir(), "state")
	addr := scanNode(t, &mode, &scans)
	check(t, run(t.Context(), []string{"-dir", dir, "add", "-name", "lab", "-address", addr, "-prefix", "d:", "-auth", "none", "-read-only"}))
	s := session(t, dir, false)
	query := Scan{Name: "lab", Prefix: "d:"}
	var page Page
	check(t, call(t.Context(), s, "scan", query, &page))
	if len(page.Keys) != 1 || page.Keys[0] != "d:local" || !page.Truncated || page.Cursor == "" {
		t.Fatal("standalone control", page)
	}

	// The same registration and session must not cache a standalone verdict.
	mode.Store("cluster")
	next := query
	next.Cursor = page.Cursor
	if err := call(t.Context(), s, "scan", next, &Page{}); err == nil || !strings.Contains(err.Error(), "Redis Cluster") {
		t.Errorf("continued scanning after a mode change: %v", err)
	}
	for _, tc := range []struct{ mode, want string }{
		{"cluster", "Redis Cluster"},
		{"sentinel", "standalone"},
		{"private-marker", "standalone"},
		{"missing", "standalone"},
		{"denied", "HELLO 2"},
		{"unsupported", "HELLO 2"},
		{"trailing", "HELLO 2"},
		{"disconnect", errDisconnect.Error()},
	} {
		mode.Store(tc.mode)
		validError := func(msg string) bool {
			return strings.Contains(msg, tc.want) && !strings.Contains(msg, "private-marker")
		}
		t.Run(tc.mode+"/mcp", func(t *testing.T) {
			r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "scan", Arguments: query})
			check(t, err)
			if !r.IsError || r.StructuredContent != nil || len(r.Content) != 1 {
				t.Fatalf("MCP returned a page for %s", tc.mode)
			}
			msg, ok := r.Content[0].(*mcp.TextContent)
			if !ok || !validError(msg.Text) {
				t.Errorf("unexpected mode error: %v", r.Content)
			}
		})
		for _, cli := range []string{"cli", "strict"} {
			t.Run(tc.mode+"/"+cli, func(t *testing.T) {
				args := []string{"scan", "-name", "lab", "-prefix", "d:"}
				if cli == "strict" {
					args = append(args, "-strict", "-pages", "512")
				}
				var stderr bytes.Buffer
				cmd := process(dir, args...)
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 || !validError(stderr.String()) {
					t.Errorf("unexpected scan response: %q %q %v", out, stderr.String(), err)
				}
			})
		}
	}
	if scans.Load() != 1 {
		t.Errorf("sent %d SCAN commands, want only the standalone control", scans.Load())
	}
}

// gate:test legacy-proof
func TestLegacyScanProof(t *testing.T) {
	var mode atomic.Value
	var scans atomic.Int32
	mode.Store("old/four")
	dir := filepath.Join(t.TempDir(), "state")
	addr := scanNode(t, &mode, &scans)
	check(t, run(t.Context(), []string{"-dir", dir, "add", "-name", "lab", "-address", addr, "-prefix", "d:", "-auth", "none", "-read-only"}))
	s := session(t, dir, false)
	q := Scan{Name: "lab", Prefix: "d:"}
	var first Page
	check(t, call(t.Context(), s, "scan", q, &first))
	if first.Cursor == "" || !first.Truncated || len(first.Keys) != 1 || first.Keys[0] != "d:local" {
		t.Fatal(first)
	}
	q.Cursor = first.Cursor
	for _, tc := range []string{"cluster", "sentinel", "newer", "ambiguous", "malformed", "denied", "conflict", "duplicate", "missing", "blocked", "disconnect"} {
		t.Run(tc, func(t *testing.T) {
			mode.Store("old/" + tc)
			r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "scan", Arguments: q})
			check(t, err)
			if !r.IsError || r.StructuredContent != nil || len(r.Content) != 1 || r.Content[0].(*mcp.TextContent).Text != errLegacyScan.Error() {
				t.Fatalf("unverified page for %s: %v", tc, r.Content)
			}
			var stderr bytes.Buffer
			cmd := process(dir, "scan", "-strict", "-name", "lab", "-prefix", "d:")
			cmd.Stderr = &stderr
			out, e := cmd.Output()
			if e == nil || len(out) != 0 || !strings.Contains(stderr.String(), errLegacyScan.Error()) || strings.Contains(stderr.String(), "private-marker") || scans.Load() != 1 {
				t.Fatal("legacy CLI accepted or leaked unverified data", tc)
			}
		})
	}
	mode.Store("old/five")
	var last Page
	check(t, call(t.Context(), s, "scan", q, &last))
	if last.Truncated || last.Cursor != "" || len(last.Keys) != 1 || scans.Load() != 2 {
		t.Fatal("Redis 5 control", last)
	}
}
