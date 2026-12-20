package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/diandian921/RedisPilot/internal/registry"
)

var errConfig = errors.New("invalid or conflicting client configuration; original file preserved")

type registration struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}
type setupPlan struct {
	Client  string       `json:"client"`
	Config  string       `json:"config"`
	Change  string       `json:"change"`
	Entry   registration `json:"redispilot"`
	Applied bool         `json:"applied"`
}

func setup(dir string, args []string) error {
	f := flag.NewFlagSet("setup", flag.ContinueOnError)
	client := f.String("client", "", "codex or claude")
	path := f.String("config", "", "explicit config.toml or .mcp.json file")
	mode := f.String("mode", "serve", "serve or auto")
	remove := f.Bool("remove", false, "unregister the matching entry only; keep all data")
	apply := f.Bool("apply", false, "apply the proposed registration")
	replace := f.Bool("replace", false, "authorize replacing a different RedisPilot entry")
	noSkill := f.Bool("no-skill", false, "pure MCP")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || dir == "" || *path == "" || (*client != "codex" && *client != "claude") || (*mode != "serve" && *mode != "auto") {
		return errInvalid
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	entry := registration{exe, []string{"-dir", dir, *mode}}
	if *noSkill {
		entry.Args = append(entry.Args, "-no-skill")
	}
	limit := maxConfigSize
	if *remove {
		// RC1 could append an entry to an already near-limit input.
		limit = maxLegacyConfigSize
	}
	original, err := readConfig(*path, limit)
	if err != nil {
		return err
	}
	var updated []byte
	var change string
	if *client == "codex" {
		updated, change, err = codexConfig(original, entry)
	} else {
		updated, change, err = claudeConfig(original, entry)
	}
	if err != nil {
		return err
	}
	if *remove {
		if *replace {
			return errInvalid
		}
		switch change {
		case "add":
			updated = original
			change = "unchanged"
		case "unchanged":
			updated, err = unregister(*client, original)
			if err != nil {
				return err
			}
			// RC1 could add both the server and its parent to a nearly full
			// JSON object. Drop an empty parent only if necessary and only
			// when replaying the installer reproduces every input byte.
			if *client == "claude" && len(updated) > maxConfigSize {
				restored, e := jsonField(updated, "mcpServers", func(value []byte) ([]byte, error) {
					if !bytes.Equal(value, []byte("{}")) {
						return nil, errConfig
					}
					return nil, nil
				})
				if e != nil {
					return errConfig
				}
				replay, action, e := claudeConfig(restored, entry)
				if e != nil || action != "add" || !bytes.Equal(replay, original) {
					return errConfig
				}
				updated = restored
			}
			change = "remove"
		default:
			return errConfig
		}
	}
	// A successful preview or write must remain readable for the next update.
	if len(updated) > maxConfigSize {
		return errConfig
	}
	plan := setupPlan{*client, *path, change, entry, false}
	if *apply && change != "unchanged" {
		if change == "replace" && !*replace {
			return errors.New("review setup preview and specify -replace for an existing entry")
		}
		if err = os.MkdirAll(filepath.Dir(*path), 0700); err != nil {
			return err
		}
		if err = commitConfig(*path, original, updated, swapConfig); err != nil {
			return err
		}
		plan.Applied = true
	}
	return emit(plan, nil)
}

const maxConfigSize = 4 << 20
const maxLegacyConfigSize = maxConfigSize + (64 << 10)

func configBytes(path string) ([]byte, error) {
	return readConfig(path, maxConfigSize)
}

func readConfig(path string, limit int) ([]byte, error) {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return nil, errConfig
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, errConfig
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, errConfig
	}
	return data, nil
}

const beginBlock = "# BEGIN RedisPilot managed MCP\n"
const endBlock = "# END RedisPilot managed MCP\n"

func codexConfig(original []byte, entry registration) ([]byte, string, error) {
	parse := func(data []byte) (map[string]any, error) {
		var doc map[string]any
		if _, err := toml.Decode(string(data), &doc); err != nil {
			return nil, errConfig
		}
		return doc, nil
	}
	doc, err := parse(original)
	if err != nil {
		return nil, "", err
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	change := "add"
	base := string(original)
	var suffix string
	_, exists := servers["redispilot"]
	// Reject orphan, duplicate and partial markers before creating a block.
	want := 0
	if exists {
		want = 1
	}
	if strings.Count(base, strings.TrimSpace(beginBlock)) != want || strings.Count(base, strings.TrimSpace(endBlock)) != want {
		return nil, "", errConfig
	}
	if exists {
		// Only replace our delimited section. Verify no other parsed settings change.
		change = "replace"
		before, tail, ok := strings.Cut(base, beginBlock)
		managed, after, closed := strings.Cut(tail, endBlock)
		if !ok || !closed {
			return nil, "", errConfig
		}
		// A comment does not terminate a TOML table. Refuse to adopt fields
		// or subtables that belong to this registration outside our delimiters.
		own, err := parse([]byte(managed))
		if err != nil {
			return nil, "", err
		}
		ownServers, _ := own["mcp_servers"].(map[string]any)
		if !reflect.DeepEqual(ownServers["redispilot"], servers["redispilot"]) {
			return nil, "", errConfig
		}
		base, suffix = before, after
		delete(servers, "redispilot")
	}
	var block bytes.Buffer
	block.WriteString(beginBlock)
	if err = toml.NewEncoder(&block).Encode(map[string]any{"mcp_servers": map[string]any{"redispilot": map[string]any{"command": entry.Command, "args": entry.Args}}}); err != nil {
		return nil, "", errConfig
	}
	block.WriteString(endBlock)
	// Encode a single table to avoid redeclaring the mcp_servers parent.
	section := strings.Replace(block.String(), "[mcp_servers]\n", "", 1)
	if base != "" && !strings.HasSuffix(base, "\n") {
		base += "\n"
	}
	result := []byte(base + section + suffix)
	after, err := parse(result)
	if err != nil {
		return nil, "", errConfig
	}
	out, ok := after["mcp_servers"].(map[string]any)
	if !ok || out["redispilot"] == nil {
		return nil, "", errConfig
	}
	delete(out, "redispilot")
	if len(out) == 0 && servers == nil {
		delete(after, "mcp_servers")
	}
	if doc == nil {
		doc = make(map[string]any)
	}
	if !reflect.DeepEqual(doc, after) {
		return nil, "", errConfig
	}
	if bytes.Equal(result, original) {
		change = "unchanged"
	}
	return result, change, nil
}

// Replace a single JSON value by byte offsets. Preserve unrelated settings,
// numeric precision, indentation and ordering, and reject ambiguous duplicate keys.
func jsonField(raw []byte, key string, edit func([]byte) ([]byte, error)) ([]byte, error) {
	if !json.Valid(raw) {
		return nil, errConfig
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return nil, errConfig
	}
	objectStart := int(d.InputOffset())
	start, end := 0, 0
	previous, following := 0, 0
	seen := map[string]bool{}
	for d.More() {
		prev := int(d.InputOffset())
		k, err := d.Token()
		if err != nil {
			return nil, errConfig
		}
		name, ok := k.(string)
		if !ok || seen[name] {
			return nil, errConfig
		}
		seen[name] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, errConfig
		}
		if name == key {
			previous = prev
			if len(seen) == 1 {
				previous = objectStart
			}
			end = int(d.InputOffset())
			following = end
			if d.More() {
				following = int(d.InputOffset()) + 1
			}
			start = end - len(value)
		}
	}
	data, err := edit(raw[start:end])
	if err != nil {
		return nil, err
	}
	if data == nil {
		if end == 0 {
			return nil, errConfig
		}
		if previous > objectStart {
			start = previous
		} else {
			start = objectStart
			end = following
		}
	} else if end == 0 {
		start = bytes.LastIndexByte(raw, '}')
		end = start
		prefix := ""
		if len(seen) > 0 {
			prefix = ","
		}
		field, _ := json.Marshal(key)
		data = append([]byte(prefix+string(field)+":"), data...)
	}
	return bytes.Join([][]byte{raw[:start], data, raw[end:]}, nil), nil
}
func claudeConfig(original []byte, entry registration) ([]byte, string, error) {
	if len(original) == 0 {
		original = []byte("{}\n")
	}
	change := "add"
	expected, _ := json.Marshal(entry)
	result, err := jsonField(original, "mcpServers", func(servers []byte) ([]byte, error) {
		if len(servers) == 0 {
			servers = []byte("{}")
		}
		return jsonField(servers, "redispilot", func(old []byte) ([]byte, error) {
			if len(old) > 0 {
				change = "replace"
				var decoded registration
				d := json.NewDecoder(bytes.NewReader(old))
				d.DisallowUnknownFields()
				if d.Decode(&decoded) == nil && reflect.DeepEqual(decoded, entry) {
					change = "unchanged"
					return old, nil
				}
			}
			return expected, nil
		})
	})
	return result, change, err
}

// Transfer only portable metadata. The destination must supply an explicit
// endpoint, prefix and credential source and pass the normal connection probe.
type portable struct {
	Name         string `json:"name"`
	DB           int    `json:"db"`
	TLS          bool   `json:"tls"`
	RequiresAuth bool   `json:"requires_auth"`
	UsesACL      bool   `json:"uses_acl"`
}
type transfer struct {
	Schema  string     `json:"schema"`
	Targets []portable `json:"targets"`
}

func exportConnections(items []Connection) transfer {
	out := transfer{Schema: "redispilot/v1", Targets: []portable{}}
	for _, c := range items {
		out.Targets = append(out.Targets, portable{c.Name, c.DB, c.TLS, c.Auth != registry.NoAuth, c.Username != ""})
	}
	return out
}
func verifyImport(path string, c Connection) error {
	data, err := configBytes(path)
	if err != nil || len(data) == 0 {
		return errInvalid
	}
	var meta transfer
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&meta) != nil || d.Decode(&struct{}{}) != io.EOF || meta.Schema != "redispilot/v1" || len(meta.Targets) > 32 {
		return errInvalid
	}
	target := exportConnections([]Connection{c}).Targets[0]
	seen := map[string]bool{}
	for _, item := range meta.Targets {
		if !aliasPattern.MatchString(item.Name) || seen[item.Name] || item.DB < 0 || item.DB > 65535 {
			return errInvalid
		}
		seen[item.Name] = true
		if item.Name == target.Name && item != target {
			return errInvalid
		}
	}
	if !seen[target.Name] {
		return errInvalid
	}
	return nil
}

// Uninstall operates only after the normal planner has confirmed an exact
// match, including executable, state path, mode and skill selection.
func unregister(client string, original []byte) ([]byte, error) {
	if client == "codex" {
		head, tail, ok := strings.Cut(string(original), beginBlock)
		_, rest, closed := strings.Cut(tail, endBlock)
		if !ok || !closed {
			return nil, errConfig
		}
		data := []byte(head + rest)
		var before, after map[string]any
		if _, err := toml.Decode(string(original), &before); err != nil {
			return nil, errConfig
		}
		if _, err := toml.Decode(string(data), &after); err != nil {
			return nil, errConfig
		}
		servers, _ := before["mcp_servers"].(map[string]any)
		delete(servers, "redispilot")
		if len(servers) == 0 && after["mcp_servers"] == nil {
			delete(before, "mcp_servers")
		}
		if len(before) != 0 || len(after) != 0 {
			if !reflect.DeepEqual(before, after) {
				return nil, errConfig
			}
		}
		return data, nil
	}
	data, err := jsonField(original, "mcpServers", func(servers []byte) ([]byte, error) {
		return jsonField(servers, "redispilot", func(_ []byte) ([]byte, error) { return nil, nil })
	})
	if err != nil || !json.Valid(data) {
		return nil, errConfig
	}
	return data, nil
}
