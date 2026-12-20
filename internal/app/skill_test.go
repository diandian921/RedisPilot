package app

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// gate:test skill-discovery
func TestSkillDiscovery(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	for _, method := range []string{"skills/list", "skills/get"} {
		check(t, mcp.AddSendingCustomMethod[*skillParams, *skillResult](client, method))
	}
	s, err := client.Connect(ctx, &mcp.CommandTransport{Command: process(dir, "serve")}, nil)
	check(t, err)
	defer s.Close()
	if _, ok := s.InitializeResult().Capabilities.Extensions[extension]; !ok {
		t.Fatal("no extension")
	}
	list, err := mcp.CallCustomMethod[*skillParams, *skillResult](ctx, s, "skills/list", &skillParams{})
	check(t, err)
	if len(list.Skills) != 1 || list.Skills[0].Frontmatter["name"] != "redispilot" {
		t.Fatal("missing skill")
	}
	if _, err := mcp.CallCustomMethod[*skillParams, *skillResult](ctx, s, "skills/list", &skillParams{Cursor: "stale"}); err == nil {
		t.Fatal("unexpected Skill pagination accepted")
	}
	get, err := mcp.CallCustomMethod[*skillParams, *skillResult](ctx, s, "skills/get", &skillParams{URI: list.Skills[0].URI})
	check(t, err)
	if get.Skill == nil || get.Skill.URI != skillURI || len(get.Skill.Resources) != 6 {
		t.Fatal("manifest mismatch")
	}
	for _, item := range get.Skill.Resources {
		uri := item["uri"].(string)
		data, e := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
		check(t, e)
		body := data.Contents[0].Text
		if len(body) == 0 || data.Contents[0].URI != uri || item["digest"] != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body))) {
			t.Fatal("resource mismatch")
		}
	}
	if _, e := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://redispilot/../config.json"}); e == nil {
		t.Fatal("unpublished resource")
	}
	resource, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: get.Skill.URI})
	check(t, err)
	text := resource.Contents[0].Text
	if text != skillBody || get.Skill.Resources[0]["digest"] != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text))) {
		t.Fatal("resource digest")
	}
	if _, err = mcp.CallCustomMethod[*skillParams, *skillResult](ctx, s, "skills/get", &skillParams{URI: "skill://other/SKILL.md"}); err == nil {
		t.Fatal("unknown skill")
	}
	tools, err := s.ListTools(ctx, nil)
	check(t, err)
	want := map[string]bool{"list_connections": true, "inspect": true, "scan": true, "read": true}
	for _, tool := range tools.Tools {
		if !want[tool.Name] {
			t.Fatalf("unexpected reader tool %s", tool.Name)
		}
		delete(want, tool.Name)
	}
	if len(want) != 0 || tools.NextCursor != "" {
		t.Fatal("reader surface changed")
	}
	pure := helperClient(t, process(dir, "serve", "-no-skill"), nil)
	if _, ok := pure.InitializeResult().Capabilities.Extensions[extension]; ok {
		t.Fatal("skill still published")
	}
	check(t, call(ctx, pure, "list_connections", struct{}{}, &Listing{}))
	if _, err := pure.ReadResource(ctx, &mcp.ReadResourceParams{URI: skillURI}); err == nil {
		t.Fatal("disabled resource")
	}
}

// gate:test skill-install
func TestSkillInstall(t *testing.T) {
	root := t.TempDir()
	check(t, installSkill(root))
	check(t, installSkill(root))
	path := filepath.Join(root, "redispilot", "SKILL.md")
	b, err := os.ReadFile(path)
	check(t, err)
	if string(b) != skillBody {
		t.Fatal("installed skill mismatch")
	}
	check(t, os.WriteFile(path, []byte("custom"), 0600))
	if installSkill(root) == nil {
		t.Fatal("overwrote custom skill")
	}
}

// Distinguish the cases described in the Skill using actual Redis replies.
// gate:test skill-cache-evidence
func TestSkillCacheEvidence(t *testing.T) {
	p, c, r, _ := lab(t)
	ctx := t.Context()
	key := KeyInput{r.Name, "d:profile"}
	check(t, c.HSet(ctx, key.Key, "present", "", "other", "must-not-read").Err())
	info, err := p.inspect(ctx, key)
	check(t, err)
	if info.Type != "hash" || info.Length == nil || *info.Length != 2 || info.TTL == nil || *info.TTL != -1 || len(info.Entries) != 0 {
		t.Fatal("persistent hash metadata")
	}
	missing, err := p.read(ctx, Read{KeyInput: key, Field: "absent"})
	check(t, err)
	if missing.Type != "hash" || len(missing.Entries) != 0 {
		t.Fatal("missing field mistaken for missing key")
	}
	empty, err := p.read(ctx, Read{KeyInput: key, Field: "present"})
	check(t, err)
	if len(empty.Entries) != 1 || empty.Entries[0].Field != "present" || empty.Entries[0].Value != "" {
		t.Fatal("empty string or field isolation")
	}
	for field, want := range map[string]int{"absent": 0, "present": 1, "other": 1} {
		masked, err := p.readTool(ctx, readOptions{Read: Read{KeyInput: key, Field: field}, Redact: true})
		check(t, err)
		if masked.Type != "hash" || masked.RedactedCount == nil || *masked.RedactedCount != want || len(masked.Entries) != 0 || masked.Value != nil {
			t.Fatal("masked field presence is ambiguous")
		}
	}
	check(t, c.Del(ctx, key.Key).Err())
	gone, err := p.inspect(ctx, key)
	check(t, err)
	if gone.Type != "none" || gone.TTL != nil || gone.Length != nil {
		t.Fatal("missing key with stale metadata")
	}
	check(t, c.Set(ctx, key.Key, "", 0).Err())
	zero, err := p.inspect(ctx, key)
	check(t, err)
	if zero.Type != "string" || zero.Length == nil || *zero.Length != 0 {
		t.Fatal("empty string mistaken for missing key")
	}
}

// gate:test skill-invalid-input
func TestSkillInvalidInput(t *testing.T) {
	t.Run("header", func(t *testing.T) {
		// skillBody is embedded once at startup. Keep this test serial.
		original := skillBody
		defer func() { skillBody = original }()
		for _, tc := range []struct{ body, want string }{
			{"no header", "missing skill header"},
			{"---\nname: redispilot\n", "unclosed skill header"},
		} {
			skillBody = tc.body
			server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			if err := registerSkill(server); err == nil || err.Error() != tc.want {
				t.Fatalf("malformed Skill: %v", err)
			}
		}
	})
	t.Run("output", func(t *testing.T) {
		if err := installSkill(""); err == nil {
			t.Fatal("missing root accepted")
		}
		dir := t.TempDir()
		file := filepath.Join(dir, "redispilot")
		check(t, os.WriteFile(file, []byte("keep"), 0600))
		if err := installSkill(dir); err == nil {
			t.Fatal("file used as a directory")
		}
		b, err := os.ReadFile(file)
		check(t, err)
		if string(b) != "keep" {
			t.Fatal("existing path changed")
		}
	})
}
