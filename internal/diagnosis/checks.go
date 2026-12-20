// Package diagnosis evaluates caller-supplied expectations without retaining data.
// gate:file checks
package diagnosis

import (
	"encoding/json"
	"errors"
	"unicode/utf8"
)

type Checks struct {
	ExpectedType string `json:"expected_type,omitempty"`
	MinTTL       *int64 `json:"min_ttl_ms,omitempty"`
	MaxTTL       *int64 `json:"max_ttl_ms,omitempty"`
	Encoding     string `json:"encoding,omitempty" jsonschema:"Explicit bounded String content check: json or utf8. Requires read permission."`
}

type Finding struct {
	Type     string `json:"type_check,omitempty"`
	TTL      string `json:"ttl_check,omitempty"`
	Encoding string `json:"encoding_check,omitempty"`
}

func (c Checks) Validate() error {
	switch c.ExpectedType {
	case "", "string", "hash", "set", "zset", "list", "stream":
	default:
		return errors.New("unknown expected Redis type")
	}
	if c.MinTTL != nil && *c.MinTTL < 0 || c.MaxTTL != nil && *c.MaxTTL < 0 || c.MinTTL != nil && c.MaxTTL != nil && *c.MinTTL > *c.MaxTTL {
		return errors.New("expected a nonnegative, ordered TTL range in milliseconds")
	}
	if c.Encoding != "" && (c.Encoding != "json" && c.Encoding != "utf8" || c.ExpectedType != "" && c.ExpectedType != "string") {
		return errors.New("encoding must be json or utf8 for a String")
	}
	return nil
}

func (c Checks) Evaluate(kind string, ttl *int64) Finding {
	f := Finding{}
	if c.ExpectedType != "" {
		f.Type = "match"
		if kind == "none" {
			f.Type = "missing"
		} else if kind != c.ExpectedType {
			f.Type = "mismatch"
		}
	}
	if c.MinTTL != nil || c.MaxTTL != nil {
		switch {
		case kind == "none":
			f.TTL = "missing"
		case ttl == nil:
			f.TTL = "unknown"
		case *ttl == -1:
			f.TTL = "persistent"
		case c.MinTTL != nil && *ttl < *c.MinTTL:
			f.TTL = "below_min"
		case c.MaxTTL != nil && *ttl > *c.MaxTTL:
			f.TTL = "above_max"
		default:
			f.TTL = "in_range"
		}
	}
	if c.Encoding != "" {
		switch kind {
		case "none":
			f.Encoding = "missing"
		case "string":
			f.Encoding = "too_large"
		default:
			f.Encoding = "not_string"
		}
	}
	return f
}

// A prefix is never evidence of a valid or invalid full document.
func (c Checks) CheckValue(value string, expectedLength int64) string {
	if int64(len(value)) != expectedLength {
		return "changed"
	}
	if !utf8.ValidString(value) || c.Encoding == "json" && !json.Valid([]byte(value)) {
		return "invalid"
	}
	return "valid"
}
