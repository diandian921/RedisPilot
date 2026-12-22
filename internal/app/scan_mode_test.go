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
				for {
					var count int
					if _, err := fmt.Fscanf(r, "*%d\r\n", &count); err != nil || count < 1 || count > 16 {
						return
					}
					var cmd string
					for i := 0; i < count; i++ {
						var size int
						if _, err := fmt.Fscanf(r, "$%d\r\n", &size); err != nil || size < 0 || size > 1024 {
							return
						}
						arg := make([]byte, size+2)
						if _, err := io.ReadFull(r, arg); err != nil {
							return
						}
						if i == 0 {
							cmd = strings.ToLower(string(arg[:size]))
						}
					}
					switch cmd {
					case "hello":
						switch value := mode.Load().(string); value {
						case "denied":
							io.WriteString(c, "-NOPERM private-marker\r\n")
						case "unsupported":
							io.WriteString(c, "-ERR unknown command private-marker\r\n")
						case "missing":
							io.WriteString(c, "*0\r\n")
						default:
							fmt.Fprintf(c, "*2\r\n+mode\r\n+%s\r\n", value)
						}
					case "ping":
						io.WriteString(c, "+PONG\r\n")
					case "scan":
						scans.Add(1)
						cursor := 0
						if mode.Load() == "standalone" {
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
	for _, flag := range [][]string{nil, {"-strict", "-pages", "512"}} {
		args := append([]string{"scan", "-name", "lab", "-prefix", "d:"}, flag...)
		var stderr bytes.Buffer
		cmd := process(dir, args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err == nil || len(out) != 0 || !strings.Contains(stderr.String(), "Redis Cluster") {
			t.Errorf("CLI %v accepted a node-local scan: %q %q %v", flag, out, stderr.String(), err)
		}
	}
	for _, tc := range []struct{ mode, want string }{
		{"cluster", "Redis Cluster"},
		{"sentinel", "standalone"},
		{"private-marker", "standalone"},
		{"missing", "standalone"},
		{"denied", "HELLO 2"},
		{"unsupported", "HELLO 2"},
	} {
		mode.Store(tc.mode)
		r, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "scan", Arguments: query})
		check(t, err)
		if !r.IsError || r.StructuredContent != nil || len(r.Content) != 1 {
			t.Errorf("MCP returned a page for %s", tc.mode)
			continue
		}
		msg := r.Content[0].(*mcp.TextContent).Text
		if !strings.Contains(msg, tc.want) || strings.Contains(msg, "private-marker") {
			t.Errorf("unexpected mode error: %q", msg)
		}
	}
	if scans.Load() != 1 {
		t.Errorf("sent %d SCAN commands, want only the standalone control", scans.Load())
	}
}
