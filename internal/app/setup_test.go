package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSetupSafeUpdates(t *testing.T) {
	entry := registration{"/tmp/with spaces/bin", []string{"-dir", "/path/with \"quote\"", "auto"}}
	for _, tc := range []struct {
		name, config string
		edit         func([]byte, registration) ([]byte, string, error)
	}{
		{"codex", "", codexConfig},
		{"codex-other", "# unchanged\n[mcp_servers.other]\ncommand = 'other'\nargs = ['--x']\n", codexConfig},
		{"claude", "", claudeConfig},
		{"claude-other", `{"mcpServers":{"other": {"large":9007199254740993}}, "unrelated":true}`, claudeConfig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, op, err := tc.edit([]byte(tc.config), entry)
			check(t, err)
			if op != "add" {
				t.Fatal(op)
			}
			b, op, err := tc.edit(a, entry)
			check(t, err)
			if !bytes.Equal(a, b) || op != "unchanged" {
				t.Fatalf("not idempotent: %s", b)
			}
			next := entry
			next.Command = "/tmp/next"
			c, op, err := tc.edit(b, next)
			check(t, err)
			if op != "replace" || bytes.Contains(c, []byte(entry.Command)) {
				t.Fatal("upgrade", op)
			}
			restored, op, err := tc.edit(c, entry)
			check(t, err)
			if op != "replace" || !bytes.Equal(a, restored) {
				t.Fatal("rollback")
			}
			if strings.HasPrefix(tc.name, "codex") && !bytes.HasPrefix(restored, []byte(tc.config)) {
				t.Fatal("other TOML changed")
			}
			if tc.name == "claude-other" && !bytes.Contains(restored, []byte(`"other": {"large":9007199254740993}`)) {
				t.Fatal("other JSON changed")
			}
		})
	}
	for _, bad := range []string{`{"mcpServers":{},"mcpServers":{}}`, `{"mcpServers":[]}`, `{"mcpServers":{"redispilot":1,"redispilot":2}}`} {
		if _, _, err := claudeConfig([]byte(bad), entry); err == nil {
			t.Fatal("ambiguous JSON")
		}
	}
	if _, _, err := codexConfig([]byte("[mcp_servers.redispilot]\ncommand='other'"), entry); err == nil {
		t.Fatal("unmanaged TOML")
	}
}
func TestSetupPreviewAndApply(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client", "settings.json")
	args := []string{"-client", "claude", "-config", path}
	check(t, setup(dir, args))
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("preview wrote file")
	}
	args = append(args, "-apply")
	check(t, setup(dir, args))
	check(t, setup(dir, args))
	old, err := os.ReadFile(path)
	check(t, err)
	args = append(args, "-mode", "auto")
	if setup(dir, args) == nil {
		t.Fatal("overwrote registration")
	}
	now, err := os.ReadFile(path)
	check(t, err)
	if !bytes.Equal(old, now) {
		t.Fatal("original changed")
	}
	check(t, setup(dir, append(args, "-replace")))
}

// gate:test portable-import
func TestPortableImport(t *testing.T) {
	addr := fixture(t, "private-marker")
	t.Setenv("REDISPILOT_SECRET_MARKER", "private-marker")
	dir := t.TempDir()
	path := filepath.Join(dir, "portable.json")
	c := Connection{Name: "demo", Prefix: "sensitive:", Address: addr, Auth: "env", Description: "private-marker", Username: "", Access: "write-delete", ID: "old-id"}
	data, err := json.Marshal(exportConnections([]Connection{c}))
	check(t, err)
	for _, banned := range []string{"private-marker", addr, "env", "sensitive", "old-id", "write-delete"} {
		if bytes.Contains(data, []byte(banned)) {
			t.Fatal("unredacted metadata")
		}
	}
	check(t, os.WriteFile(path, data, 0600))
	state := filepath.Join(dir, "dst")
	args := []string{"-dir", state, "import", "-file", path, "-name", "demo", "-address", addr, "-prefix", "new:"}
	runImport := func(extra ...string) error { return run(context.Background(), append(args, extra...)) }
	if runImport("-auth", "none") == nil || runImport("-auth", "env", "-env", "REDISPILOT_SECRET_MISSING") == nil || runImport("-db", "1", "-auth", "env", "-env", "REDISPILOT_SECRET_MARKER") == nil {
		t.Fatal("accepted incompatible target")
	}
	check(t, runImport("-auth", "env", "-env", "REDISPILOT_SECRET_MARKER"))
	p := local(t, state, nil)
	r, err := p.db.get(t.Context(), "demo", false)
	check(t, err)
	if r.Access != locked || r.ID == "old-id" || r.ID == "" || r.Prefix != "new:" {
		t.Fatal("unsafe import")
	}
}

func TestUnregisterIsScoped(t *testing.T) {
	entry := registration{"/test", []string{"serve"}}
	raw, _ := json.Marshal(entry)
	field := `"redispilot":` + string(raw)
	for _, body := range []string{field, field + "  ,\"other\":123", `"other":123, ` + field, `"other":123, ` + field + `, "more":12`} {
		data := []byte(`{"mcpServers":{ ` + body + ` },"keep":9007199254740993}`)
		out, err := unregister("claude", data)
		check(t, err)
		if bytes.Contains(out, []byte("redispilot")) || !bytes.Contains(out, []byte("9007199254740993")) || strings.Count(body, "other") != strings.Count(string(out), "other") {
			t.Fatal(string(out))
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	orig := []byte("# untouched\n[mcp_servers.other]\ncommand='other'\n")
	check(t, os.WriteFile(path, orig, 0600))
	flags := []string{"-client", "codex", "-config", path, "-apply"}
	check(t, setup(dir, flags))
	flags = append(flags, "-remove")
	if setup(filepath.Join(dir, "other"), flags) == nil {
		t.Fatal("removed a different registration")
	}
	check(t, setup(dir, flags))
	check(t, setup(dir, flags))
	got, err := os.ReadFile(path)
	check(t, err)
	if !bytes.Equal(orig, got) {
		t.Fatal(string(got))
	}
}

func TestRejectCodexUnmanagedTail(t *testing.T) {
	for _, body := range []string{"", "[mcp_servers.other]\ncommand='keep'\n"} {
		for _, extra := range []string{"enabled=false\n", "[mcp_servers.redispilot.env]\nQA='added'\n"} {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			check(t, os.WriteFile(path, []byte(body), 0600))
			args := []string{"-client", "codex", "-config", path, "-apply"}
			check(t, setup(dir, args))
			raw, err := os.ReadFile(path)
			check(t, err)
			original := append(raw, extra...)
			check(t, os.WriteFile(path, original, 0600))
			for _, flags := range [][]string{{"-remove"}, {"-mode", "auto", "-replace"}} {
				if setup(dir, append(args, flags...)) == nil {
					t.Error("accepted unmanaged target properties", flags)
				}
				after, e := os.ReadFile(path)
				check(t, e)
				if !bytes.Equal(original, after) {
					t.Error("modified configuration after conflict")
					break
				}
			}
		}
	}
}

func TestRejectOversizeResult(t *testing.T) {
	for _, client := range []string{"claude", "codex"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings")
		raw := bytes.Repeat([]byte(" "), (4<<20)-10)
		if client == "claude" {
			copy(raw, "{}")
		} else {
			raw[0] = '#'
			raw[len(raw)-1] = '\n'
		}
		check(t, os.WriteFile(path, raw, 0600))
		args := []string{"-client", client, "-config", path}
		for _, flags := range [][]string{nil, {"-apply"}} {
			if setup(dir, append(args, flags...)) == nil {
				t.Error("oversize result accepted", client, flags)
			}
			now, e := os.ReadFile(path)
			check(t, e)
			if !bytes.Equal(raw, now) {
				t.Error("changed input", client)
			}
		}
	}
}

func TestDecimalDB(t *testing.T) {
	ctx := t.Context()
	addr := fixture(t, "")
	for _, db := range []int{8, 10} {
		check(t, seed(t, addr, db, "").Set(ctx, "q:k", strconv.Itoa(db), 0).Err())
	}
	for _, number := range []string{"010", "08", "10"} {
		want, err := strconv.Atoi(number)
		check(t, err)
		for _, action := range []string{"approve", "add", "import"} {
			t.Run(action+number, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "state")
				args := []string{"-dir", dir, action, "-name", "demo", "-db", number, "-address", addr, "-auth", "none", "-prefix", "q:"}
				if action == "import" {
					raw, e := json.Marshal(exportConnections([]Connection{{Name: "demo", Auth: "none", DB: want}}))
					check(t, e)
					path := filepath.Join(t.TempDir(), "targets.json")
					check(t, os.WriteFile(path, raw, 0600))
					args = append(args, "-file", path)
				}
				check(t, run(ctx, args))
				p := local(t, dir, nil)
				rec, e := p.db.get(ctx, "demo", action == "approve")
				check(t, e)
				if rec.DB != want {
					t.Fatalf("input %s registered as %d", number, rec.DB)
				}
				if action == "approve" {
					_, e = p.activate(ctx, Identity{rec.Name, rec.Revision})
					check(t, e)
				}
				got, e := p.read(ctx, Read{KeyInput: KeyInput{"demo", "q:k"}})
				check(t, e)
				if got.Value == nil || *got.Value != strconv.Itoa(want) {
					t.Fatal("wrong database")
				}
			})
		}
	}
}

func TestOrphanMarkers(t *testing.T) {
	for _, text := range []string{beginBlock + endBlock, beginBlock, strings.TrimSpace(endBlock), strings.ReplaceAll(beginBlock+endBlock, "\n", "\r\n")} {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.toml")
		check(t, os.WriteFile(path, []byte(text), 0600))
		for _, apply := range [][]string{nil, {"-apply"}} {
			args := []string{"-client", "codex", "-config", path}
			if setup(dir, append(args, apply...)) == nil {
				t.Errorf("adopted ambiguous markers %q", text)
			}
			got, e := os.ReadFile(path)
			check(t, e)
			if string(got) != text {
				t.Error("changed ambiguous file")
				break
			}
		}
	}
}

func TestNoopLargeUninstall(t *testing.T) {
	for _, client := range []string{"claude", "codex"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "config")
		orig := bytes.Repeat([]byte(" "), maxConfigSize-10)
		if client == "claude" {
			copy(orig, "{}")
		} else {
			orig[0] = '#'
		}
		check(t, os.WriteFile(path, orig, 0600))
		for _, flags := range [][]string{nil, {"-apply"}} {
			args := []string{"-client", client, "-config", path, "-remove"}
			if e := setup(dir, append(args, flags...)); e != nil {
				t.Error(client, flags, e)
			}
			got, e := os.ReadFile(path)
			check(t, e)
			if !bytes.Equal(got, orig) {
				t.Fatal("no-op changed file")
			}
		}
	}
}

// gate:test config-commit
func TestConfigCommit(t *testing.T) {
	for _, when := range []string{"before", "during", "created", "locked"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			old := []byte("[mcp_servers.other]\ncommand='before'\n")
			concurrent := []byte("[mcp_servers.other]\ncommand='concurrent'\n")
			if when == "created" {
				old = nil
			} else {
				check(t, os.WriteFile(path, old, 0600))
			}
			if when == "locked" {
				check(t, os.Mkdir(path+".redispilot.lock", 0700))
			}
			edit := func() {
				p := filepath.Join(dir, "edit")
				check(t, os.WriteFile(p, concurrent, 0600))
				check(t, os.Rename(p, path))
			}
			if when == "before" || when == "created" {
				edit()
			}
			swap := func(staged, target string) (string, error) {
				if when != "during" {
					t.Fatal("unexpected exchange")
				}
				edit()
				return swapConfig(staged, target)
			}
			err := commitConfig(path, old, []byte("# replacement\n"), swap)
			if err == nil {
				t.Fatal("silent overwrite")
			}
			got, e := os.ReadFile(path)
			check(t, e)
			if when == "during" {
				files, e := filepath.Glob(filepath.Join(dir, ".redispilot-*"))
				check(t, e)
				if len(files) != 1 || !strings.Contains(err.Error(), files[0]) {
					t.Fatalf("missing recovery path: %v %v", err, files)
				}
				got, e = os.ReadFile(files[0])
				check(t, e)
			}
			if when == "locked" {
				concurrent = old
			}
			if !bytes.Equal(got, concurrent) {
				t.Error("concurrent edit lost")
			}
		})
	}
}

func TestLegacyLargeUninstall(t *testing.T) {
	for _, client := range []string{"codex", "claude"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "cfg")
		exe, e := os.Executable()
		check(t, e)
		entry := registration{exe, []string{"-dir", dir, "serve"}}
		orig := bytes.Repeat([]byte(" "), maxConfigSize-40)
		var legacy []byte
		if client == "codex" {
			orig[0] = '#'
			orig[len(orig)-1] = '\n'
			legacy, _, e = codexConfig(orig, entry)
		} else {
			copy(orig, `{"mcpServers":{}}`)
			legacy, _, e = claudeConfig(orig, entry)
		}
		check(t, e)
		if len(legacy) <= maxConfigSize {
			t.Fatal("fixture too small")
		}
		check(t, os.WriteFile(path, legacy, 0600))
		args := []string{"-client", client, "-config", path, "-apply"}
		for _, flags := range [][]string{nil, {"-remove", "-mode", "auto"}} {
			if setup(dir, append(args, flags...)) == nil {
				t.Fatal("unexpected oversized update")
			}
			now, e := os.ReadFile(path)
			check(t, e)
			if !bytes.Equal(now, legacy) {
				t.Fatal("legacy file altered")
			}
		}
		check(t, setup(dir, append(args, "-remove")))
		got, e := configBytes(path)
		check(t, e)
		if !bytes.Equal(got, orig) {
			t.Fatal("unrelated content changed")
		}
	}
}

func TestLegacyEmptyClaudeRoot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg")
	exe, e := os.Executable()
	check(t, e)
	entry := registration{exe, []string{"-dir", dir, "serve"}}
	for _, head := range []string{"{}", "  {}", `{"other":1}`} {
		orig := bytes.Repeat([]byte(" "), maxConfigSize-10)
		copy(orig, head)
		legacy, _, e := claudeConfig(orig, entry)
		check(t, e)
		check(t, os.WriteFile(path, legacy, 0600))
		check(t, setup(dir, []string{"-client", "claude", "-config", path, "-remove", "-apply"}))
		got, e := configBytes(path)
		check(t, e)
		if !bytes.Equal(got, orig) {
			t.Fatal("failed to restore exact JSON")
		}
	}
}

func TestMalformedClientConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	for _, tc := range []struct{ client, raw string }{
		{"codex", "[broken\n"},
		{"codex", "mcp_servers='wrong type'\n"},
		{"codex", beginBlock + "[mcp_servers.redispilot]\ncommand='old'\n" + strings.TrimSpace(endBlock)},
		{"claude", `{"mcpServers":`}, {"claude", `{"mcpServers":1}`},
	} {
		check(t, os.WriteFile(path, []byte(tc.raw), 0600))
		if setup(dir, []string{"-client", tc.client, "-config", path, "-apply", "-replace"}) == nil {
			t.Fatal("invalid configuration accepted", tc.client)
		}
		got, err := os.ReadFile(path)
		check(t, err)
		if string(got) != tc.raw {
			t.Fatal("changed malformed configuration")
		}
	}
	check(t, os.WriteFile(path, []byte("{}"), 0600))
	args := []string{"-client", "claude", "-config", path, "-apply"}
	if setup(dir, append(args, "-replace", "-remove")) != errInvalid {
		t.Fatal("contradictory operation accepted")
	}
	check(t, os.Mkdir(path+".redispilot.lock", 0700))
	if setup(dir, args) == nil {
		t.Fatal("ignored other setup writer")
	}
	got, e := os.ReadFile(path)
	check(t, e)
	if string(got) != "{}" {
		t.Fatal("contended install changed file")
	}
}

// gate:test portable-input-boundaries
func TestPortableInputBoundaries(t *testing.T) {
	c := Connection{Name: "target", DB: 1, Auth: "none"}
	path := filepath.Join(t.TempDir(), "export")
	for _, raw := range []string{
		`{"schema":"redispilot/v1","targets":[]}`,
		`{"schema":"redispilot/v2","targets":[]}`,
		`{"schema":"redispilot/v1","targets":[{"name":"target","db":1},{"name":"target","db":1}]}`,
		`{"schema":"redispilot/v1","targets":[{"name":"target","db":1,"password":"invalid"}]}`,
		`{"schema":"redispilot/v1","targets":[{"name":"target","db":1}]}{}`,
	} {
		check(t, os.WriteFile(path, []byte(raw), 0600))
		if verifyImport(path, c) != errInvalid {
			t.Fatal("accepted invalid export")
		}
	}
}
