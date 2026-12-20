// gate:file compare
package app

import (
	"context"
	"errors"
	"time"

	"github.com/diandian921/RedisPilot/internal/policy"

	"github.com/diandian921/RedisPilot/internal/admission"
)

type Inspect struct {
	KeyInput
	Also []KeyInput `json:"also,omitempty" jsonschema:"Up to 15 more explicit name and key pairs. Results follow input order."`
}

// No cross-DB snapshot is implied. Never return partial comparisons or
// repeat names, keys or values in the result.
func (p *pilot) compare(ctx context.Context, in Inspect) (Page, error) {
	return p.inspectTool(ctx, inspectOptions{Inspect: in})
}

func (p *pilot) inspectTool(ctx context.Context, in inspectOptions) (Page, error) {
	if e := in.Checks.Validate(); e != nil {
		return Page{}, e
	}
	if len(in.Also) > 15 {
		return Page{}, errors.New("inspect accepts at most 16 targets")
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
	if len(in.Also) == 0 {
		return p.inspectChecked(ctx, in.KeyInput, in.Checks)
	}
	targets := append([]KeyInput{in.KeyInput}, in.Also...)
	action := policy.Inspect
	if in.Checks.Encoding != "" {
		action = policy.Read
	}
	for _, target := range targets {
		if _, e := p.authorize(ctx, target.Name, target.Key, action); e != nil {
			return Page{}, e
		}
	}
	return compareOrdered(ctx, targets, func(ctx context.Context, k KeyInput) (Page, error) {
		return p.inspectChecked(ctx, k, in.Checks)
	})
}

type readOptions struct {
	Read
	FieldPages  bool `json:"field_pages,omitempty"`
	FieldsOnly  bool `json:"fields_only,omitempty"`
	StreamCount int  `json:"stream_count,omitempty"`
	Redact      bool `json:"redact,omitempty"`
}
type scanOptions struct {
	Scan
	Redact bool `json:"redact,omitempty"`
}

func (p *pilot) readTool(ctx context.Context, in readOptions) (Page, error) {
	out, err := p.readPage(ctx, in)
	return out.Mask(in.Redact), err
}
func (p *pilot) scanTool(ctx context.Context, in scanOptions) (Page, error) {
	out, err := p.scan(ctx, in.Scan)
	return out.Mask(in.Redact), err
}

func maskedCatalog(rows []Connection) []map[string]any {
	result := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		result = append(result, map[string]any{"db": row.DB, "access": row.Access, "tls": row.TLS})
	}
	return result
}
