// Package result separates bounded data shapes from their common wire representation.
package result

import "github.com/diandian921/RedisPilot/internal/diagnosis"

// Score stays textual to preserve Redis infinities and precision.
type Item struct {
	Value  string `json:"value"`
	Base64 bool   `json:"base64,omitempty"`
	Score  string `json:"score,omitempty"`
}

type Metadata struct {
	Type   string `json:"type"`
	TTL    *int64 `json:"ttl_ms,omitempty"`
	Length *int64 `json:"length,omitempty"`
}

type Entry struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Base64 bool   `json:"base64,omitempty"`
}
type StreamRecord struct {
	StreamID string  `json:"stream_id"`
	Entries  []Entry `json:"entries"`
}

// Page is the v1 wire contract. Build data in the appropriate shape first.
type Page struct {
	Findings      []diagnosis.Finding `json:"findings,omitempty"`
	Skipped       int                 `json:"skipped,omitempty"`
	Fields        []string            `json:"fields,omitempty"`
	Records       []StreamRecord      `json:"records,omitempty"`
	Also          []Metadata          `json:"also,omitempty"`
	Items         []Item              `json:"items,omitempty"`
	StreamID      string              `json:"stream_id,omitempty"`
	RedactedCount *int                `json:"redacted_count,omitempty"`
	Type          string              `json:"type,omitempty"`
	Length        *int64              `json:"length,omitempty"`
	TTL           *int64              `json:"ttl_ms,omitempty"`
	Keys          []string            `json:"keys,omitempty"`
	Value         *string             `json:"value,omitempty"`
	Base64        bool                `json:"base64,omitempty"`
	Entries       []Entry             `json:"entries,omitempty"`
	Truncated     bool                `json:"truncated"`
	Cursor        string              `json:"cursor,omitempty"`
}

// Redaction is a presentation option, never an authorization boundary.
func (out Page) Mask(enabled bool) Page {
	if !enabled {
		return out
	}
	count := len(out.Items) + len(out.Entries) + len(out.Keys) + len(out.Fields) + len(out.Records)
	if out.Value != nil {
		count++
	}
	return Page{Type: out.Type, Skipped: out.Skipped, RedactedCount: &count, Truncated: out.Truncated, Cursor: out.Cursor}
}

type KeyList struct {
	Keys    []string
	Skipped int
}

func (l KeyList) Page() Page { return Page{Keys: l.Keys, Skipped: l.Skipped} }

type Hash struct {
	Fields  []string
	Entries []Entry
	Skipped int
}

func (h Hash) Page() Page {
	return Page{Type: "hash", Fields: h.Fields, Entries: h.Entries, Skipped: h.Skipped}
}

type Collection struct {
	Type    string
	Items   []Item
	Skipped int
}

func (c Collection) Page() Page { return Page{Type: c.Type, Items: c.Items, Skipped: c.Skipped} }

type Stream struct {
	StreamRecord
	Records []StreamRecord
	Skipped int
}

func (s Stream) Page() Page {
	return Page{Type: "stream", StreamID: s.StreamID, Entries: s.Entries, Records: s.Records, Skipped: s.Skipped}
}
func String(text string, binary bool) Page { return Page{Type: "string", Value: &text, Base64: binary} }
func (m Metadata) Page() Page              { return Page{Type: m.Type, Length: m.Length, TTL: m.TTL} }
