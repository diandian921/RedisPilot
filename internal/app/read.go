package app

import (
	"context"
	"encoding/base64"
	"errors"
	admission "redispilot/internal/mcp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	chunk     = 2048
	pageItems = 16
)

type Scan struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix" jsonschema:"Literal prefix including the connection prefix"`
	Cursor string `json:"cursor,omitempty"`
}
type KeyInput struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}
type Read struct {
	KeyInput
	Field  string `json:"field,omitempty" jsonschema:"Select one nonempty Hash field, omit for paged reads"`
	Cursor string `json:"cursor,omitempty"`
}
type Entry struct {
	Field  string `json:"field"`
	Value  string `json:"value"`
	Base64 bool   `json:"base64,omitempty"`
}
type Page struct {
	Also          []Metadata `json:"also,omitempty"`
	Items         []Item     `json:"items,omitempty"`
	StreamID      string     `json:"stream_id,omitempty"`
	RedactedCount *int       `json:"redacted_count,omitempty"`
	Type          string     `json:"type,omitempty"`
	Length        *int64     `json:"length,omitempty"`
	TTL           *int64     `json:"ttl_ms,omitempty"`
	Keys          []string   `json:"keys,omitempty"`
	Value         *string    `json:"value,omitempty"`
	Base64        bool       `json:"base64,omitempty"`
	Entries       []Entry    `json:"entries,omitempty"`
	Truncated     bool       `json:"truncated"`
	Cursor        string     `json:"cursor,omitempty"`
}

type scope struct{ revision, kind, key, field string }
type position struct {
	scope
	next    uint64
	pending []string
	until   time.Time
}
type pageCache struct {
	sync.Mutex
	items map[string]position
}

var errCursor = errors.New("invalid or expired cursor for this query")

func (pc *pageCache) start(token string, s scope) (position, error) {
	if token == "" {
		return position{scope: s}, nil
	}
	pc.Lock()
	defer pc.Unlock()
	pos, ok := pc.items[token]
	if !ok || pos.scope != s || time.Now().After(pos.until) {
		return position{}, errCursor
	}
	return pos, nil
}
func (pc *pageCache) finish(page Page, pos position) Page {
	if pos.next == 0 && len(pos.pending) == 0 {
		return page
	}
	pc.Lock()
	defer pc.Unlock()
	if pc.items == nil {
		pc.items = make(map[string]position)
	}
	now := time.Now()
	var oldest string
	for k, v := range pc.items {
		if now.After(v.until) {
			delete(pc.items, k)
			continue
		}
		if oldest == "" || v.until.Before(pc.items[oldest].until) {
			oldest = k
		}
	}
	if len(pc.items) >= 128 {
		delete(pc.items, oldest)
	}
	pos.until = now.Add(2 * time.Minute)
	page.Cursor = uuid.NewString()
	pc.items[page.Cursor] = pos
	page.Truncated = true
	return page
}

func (p *pilot) scan(ctx context.Context, in Scan) (Page, error) {
	if !literal(in.Prefix) {
		return Page{}, errScope
	}
	return p.query(ctx, in.Name, in.Prefix, "scan", func(ctx context.Context, c *redis.Client, r record) (Page, error) {
		pos, err := p.pages.start(in.Cursor, scope{r.Revision, "scan", in.Prefix, ""})
		if err != nil {
			return Page{}, err
		}
		// COUNT is advisory. Keep the cursor at the first unvisited slot on
		// time or quota exhaustion, even after an entirely empty batch.
		until := time.Now().Add(100 * time.Millisecond)
		for i := 0; len(pos.pending) == 0 && i < 8; i++ {
			if i > 0 && (pos.next == 0 || time.Now().After(until) || !admission.More(ctx, in.Name, "scan")) {
				break
			}
			pos.pending, pos.next, err = c.Scan(ctx, pos.next, in.Prefix+"*", 64).Result()
			if err != nil {
				return Page{}, classify(err)
			}
		}
		var out Page
		budget := chunk
		for len(pos.pending) > 0 && len(out.Keys) < pageItems {
			k := pos.pending[0]
			if !strings.HasPrefix(k, in.Prefix) || !utf8.ValidString(k) || len(k) > 512 {
				return Page{}, errBudget
			}
			if len(k) > budget {
				break
			}
			out.Keys = append(out.Keys, k)
			budget -= len(k)
			pos.pending = pos.pending[1:]
		}
		return p.pages.finish(out, pos), nil
	})
}

// GETRANGE, STRLEN, HLEN and HGET can all report an empty result for a
// vanished key. Resolve that ambiguity without requiring extra Redis ACLs.
func verifyEmpty(ctx context.Context, c *redis.Client, key string, out Page) (Page, error) {
	kind, err := c.Type(ctx, key).Result()
	if err != nil {
		return Page{}, classify(err)
	}
	if kind == "none" {
		return Page{Type: "none"}, nil
	}
	if kind != out.Type {
		return Page{}, errors.New("key type changed during read")
	}
	return out, nil
}

func (p *pilot) inspect(ctx context.Context, in KeyInput) (Page, error) {
	return p.query(ctx, in.Name, in.Key, "inspect", func(ctx context.Context, c *redis.Client, r record) (Page, error) {
		kind, err := c.Type(ctx, in.Key).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		out := Page{Type: kind}
		if kind == "none" {
			return out, nil
		}
		ttl, err := c.PTTL(ctx, in.Key).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		ms := ttl.Milliseconds()
		if ttl == -2 {
			return Page{Type: "none"}, nil
		}
		if ttl == -1 {
			ms = -1
		}
		out.TTL = &ms
		var n int64
		switch kind {
		case "string":
			n, err = c.StrLen(ctx, in.Key).Result()
		case "hash":
			n, err = c.HLen(ctx, in.Key).Result()
		case "list":
			n, err = c.LLen(ctx, in.Key).Result()
		case "set":
			n, err = c.SCard(ctx, in.Key).Result()
		case "zset":
			n, err = c.ZCard(ctx, in.Key).Result()
		case "stream":
			n, err = c.XLen(ctx, in.Key).Result()
		default:
			return out, nil
		}
		if err != nil {
			if kind != "hash" && kind != "string" && classify(err) == errACL {
				return out, nil
			}
			return Page{}, classify(err)
		}
		out.Length = &n
		if n == 0 {
			return verifyEmpty(ctx, c, in.Key, out)
		}
		return out, nil
	})
}
func encodeValue(s string) (string, bool) {
	if utf8.ValidString(s) {
		return s, false
	}
	return base64.StdEncoding.EncodeToString([]byte(s)), true
}
func (p *pilot) read(ctx context.Context, in Read) (Page, error) {
	if len(in.Field) > 512 {
		return Page{}, errBudget
	}
	return p.query(ctx, in.Name, in.Key, "read", func(ctx context.Context, c *redis.Client, r record) (Page, error) {
		kind, err := c.Type(ctx, in.Key).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		pos, err := p.pages.start(in.Cursor, scope{r.Revision, kind, in.Key, in.Field})
		if err != nil {
			return Page{}, err
		}
		switch kind {
		case "none":
			return Page{Type: kind}, nil
		case "string":
			if in.Field != "" {
				return Page{}, errFieldType
			}
			offset := int64(pos.next)
			v, err := c.GetRange(ctx, in.Key, offset, offset+chunk).Result()
			if err != nil {
				return Page{}, classify(err)
			}
			if v == "" {
				return verifyEmpty(ctx, c, in.Key, Page{Type: kind, Value: &v})
			}
			pos.next = 0
			if len(v) > chunk {
				v = v[:chunk]
				pos.next = uint64(offset + chunk)
			}
			text, binary := encodeValue(v)
			return p.pages.finish(Page{Type: kind, Value: &text, Base64: binary}, pos), nil
		case "hash":
			return p.readHash(ctx, c, in, pos)
		case "list", "set", "zset", "stream":
			if in.Field != "" {
				return Page{}, errFieldType
			}
			return p.collection(ctx, c, in.Key, pos)
		default:
			return Page{}, errors.New("unsupported Redis type")
		}
	})
}
func (p *pilot) readHash(ctx context.Context, c *redis.Client, in Read, pos position) (Page, error) {
	out := Page{Type: "hash"}
	if in.Field != "" {
		n, err := c.HStrLen(ctx, in.Key, in.Field).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		if n > chunk {
			return Page{}, errors.New("Hash field exceeds 2048 bytes")
		}
		v, err := c.HGet(ctx, in.Key, in.Field).Result()
		if errors.Is(err, redis.Nil) {
			return verifyEmpty(ctx, c, in.Key, out)
		}
		if err != nil {
			return Page{}, classify(err)
		}
		pos.pending = []string{in.Field, v}
	} else if len(pos.pending) == 0 {
		var err error
		pos.pending, pos.next, err = c.HScan(ctx, in.Key, pos.next, "", pageItems).Result()
		if err != nil {
			return Page{}, classify(err)
		}
	}
	if len(pos.pending) == 0 && pos.next == 0 {
		return verifyEmpty(ctx, c, in.Key, out)
	}
	budget := chunk
	for len(pos.pending) >= 2 && len(out.Entries) < pageItems {
		k, v := pos.pending[0], pos.pending[1]
		if !utf8.ValidString(k) || len(k) > 512 || len(v) > chunk {
			return Page{}, errBudget
		}
		if len(out.Entries) > 0 && len(k)+len(v) > budget {
			break
		}
		value, binary := encodeValue(v)
		out.Entries = append(out.Entries, Entry{k, value, binary})
		budget -= len(k) + len(v)
		pos.pending = pos.pending[2:]
	}
	return p.pages.finish(out, pos), nil
}
