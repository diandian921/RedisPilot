package app

import (
	"context"
	"errors"
	"time"

	admission "redispilot/internal/mcp"
)

type Inspect struct {
	KeyInput
	Also []KeyInput `json:"also,omitempty" jsonschema:"Up to 15 more explicit name and key pairs. Results follow input order."`
}
type Metadata struct {
	Type   string `json:"type"`
	TTL    *int64 `json:"ttl_ms,omitempty"`
	Length *int64 `json:"length,omitempty"`
}

// No cross-DB snapshot is implied. Never return partial comparisons or
// repeat names, keys or values in the result.
func (p *pilot) compare(ctx context.Context, in Inspect) (Page, error) {
	if len(in.Also) > 15 {
		return Page{}, errBudget
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, target := range in.Also {
		if !aliasPattern.MatchString(target.Name) || target.Key == "" {
			return Page{}, errInvalid
		}
		if !admission.More(ctx, target.Name, "inspect") {
			return Page{}, errors.New("tool rate limit exceeded; wait one minute")
		}
	}
	out, err := p.inspect(ctx, in.KeyInput)
	if err != nil {
		return Page{}, err
	}
	for _, target := range in.Also {
		m, e := p.inspect(ctx, target)
		if e != nil {
			return Page{}, e
		}
		out.Also = append(out.Also, Metadata{m.Type, m.TTL, m.Length})
	}
	return out, nil
}

type readOptions struct {
	Read
	Redact bool `json:"redact,omitempty"`
}
type scanOptions struct {
	Scan
	Redact bool `json:"redact,omitempty"`
}

func (p *pilot) readTool(ctx context.Context, in readOptions) (Page, error) {
	out, err := p.read(ctx, in.Read)
	return out.mask(in.Redact), err
}
func (p *pilot) scanTool(ctx context.Context, in scanOptions) (Page, error) {
	out, err := p.scan(ctx, in.Scan)
	return out.mask(in.Redact), err
}

// Redaction is a presentation option, never an authorization boundary.
func (out Page) mask(enabled bool) Page {
	if !enabled {
		return out
	}
	count := len(out.Items) + len(out.Entries) + len(out.Keys)
	if out.Value != nil {
		count++
	}
	return Page{Type: out.Type, RedactedCount: &count, Truncated: out.Truncated, Cursor: out.Cursor}
}

func maskedCatalog(rows []Connection) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, map[string]any{"db": row.DB, "access": row.Access, "tls": row.TLS})
	}
	return result
}
