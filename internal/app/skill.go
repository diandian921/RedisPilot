// gate:file skill
package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	bundle "github.com/diandian921/RedisPilot/internal/setup"
)

var skillBody = bundle.Body("SKILL.md")

const skillURI = "skill://redispilot/SKILL.md"
const extension = "io.modelcontextprotocol/skills"

type skillParams struct {
	mcp.ParamsBase
	URI    string `json:"uri,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}
type manifest struct {
	URI         string            `json:"uri"`
	Frontmatter map[string]string `json:"frontmatter"`
	Resources   []map[string]any  `json:"resources"`
}
type skillResult struct {
	mcp.ResultBase
	ResultType string     `json:"resultType"`
	TTL        int        `json:"ttlMs"`
	Scope      string     `json:"cacheScope"`
	Skills     []manifest `json:"skills,omitempty"`
	Skill      *manifest  `json:"skill,omitempty"`
}

// gate:function register-skill
func registerSkill(s *mcp.Server) error {
	// This skill deliberately has just two single-line plain frontmatter fields.
	meta := map[string]string{}
	_, body, ok := strings.Cut(skillBody, "---\n")
	if !ok {
		return errors.New("missing skill header")
	}
	header, _, ok := strings.Cut(body, "\n---\n")
	if !ok {
		return errors.New("unclosed skill header")
	}
	for _, line := range strings.Split(header, "\n") {
		if k, v, ok := strings.Cut(line, ": "); ok {
			meta[k] = v
		}
	}
	entry := manifest{URI: skillURI, Frontmatter: meta}
	for _, name := range bundle.Paths() {
		uri := "skill://redispilot/" + name
		text := bundle.Body(name)
		entry.Resources = append(entry.Resources, map[string]any{"uri": uri, "digest": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text))), "size": len(text)})
		s.AddResource(&mcp.Resource{Name: name, Description: meta["description"], URI: uri, MIMEType: "text/markdown"}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "text/markdown", Text: text}}}, nil
		})
	}
	if err := mcp.AddReceivingCustomMethod(s, "skills/list", func(ctx context.Context, ss *mcp.ServerSession, q *skillParams) (*skillResult, error) {
		if q != nil && q.Cursor != "" {
			return nil, errCursor
		}
		return &skillResult{ResultType: "complete", TTL: 60000, Scope: "public", Skills: []manifest{entry}}, nil
	}); err != nil {
		return err
	}
	return mcp.AddReceivingCustomMethod(s, "skills/get", func(ctx context.Context, ss *mcp.ServerSession, q *skillParams) (*skillResult, error) {
		if q == nil || q.URI != skillURI {
			return nil, mcp.ResourceNotFoundError(skillURI)
		}
		return &skillResult{ResultType: "complete", TTL: 60000, Scope: "public", Skill: &entry}, nil
	})
}

// Export into an explicit skills root without overwriting a local customization.
// gate:function install-skill
func installSkill(root string) error {
	return bundle.Manage(root, "install", version, swapConfig)
}
