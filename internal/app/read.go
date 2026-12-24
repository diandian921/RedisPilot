package app

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/admission"
	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/result"
	"github.com/diandian921/RedisPilot/internal/wire"
)

const (
	chunk     = wire.PageBytes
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
type Page = result.Page
type Entry = result.Entry
type Item = result.Item
type StreamRecord = result.StreamRecord
type Metadata = result.Metadata

type cursorBinding struct {
	revision, kind, key, field string
	fieldsOnly, fieldPages     bool
	streamCount                int
}
type position struct {
	cursorBinding
	next     uint64
	pending  []string
	skipTail bool
	until    time.Time
}
type pageCache struct {
	sync.Mutex
	items map[string]position
}

var errFieldName = errors.New("hash field name exceeds 512 bytes")
var errFieldValue = errors.New("selected Hash field exceeds 2048 bytes; use field_pages=true (CLI: -field-pages) with the same field, up to 128 KiB")
var errCursor = errors.New("invalid or expired cursor for this query")

func (pc *pageCache) start(token string, s cursorBinding) (position, error) {
	if token == "" {
		return position{cursorBinding: s}, nil
	}
	pc.Lock()
	defer pc.Unlock()
	pos, ok := pc.items[token]
	if !ok || pos.cursorBinding != s || time.Now().After(pos.until) {
		return position{}, errCursor
	}
	return pos, nil
}
func (pc *pageCache) finish(page Page, pos position) Page {
	if pos.next == 0 && len(pos.pending) == 0 && !pos.skipTail {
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

// A zero cursor on a cluster node only completes that node's keyspace.
// Check after authorization, on the same pooled connection as SCAN. Never
// cache a mode by alias or follow other nodes outside the configured endpoint.
// gate:function standalone-scan
func requireStandaloneScan(ctx context.Context, conn *redis.Conn) error {
	hello, err := conn.Hello(ctx, 2, "", "", "").Result()
	if err != nil {
		if unknownHello(err) {
			return requireLegacyStandalone(ctx, conn)
		}
		switch cause := classify(err); cause {
		case errACL, errResponse:
			return fmt.Errorf("scan requires HELLO 2 to verify standalone mode: %w", cause)
		default:
			return cause
		}
	}
	switch hello["mode"] {
	case "standalone":
		return nil
	case "cluster":
		return errors.New("scan does not support Redis Cluster: a single node cannot enumerate the full keyspace")
	default:
		return errors.New("scan requires standalone Redis: HELLO 2 did not confirm standalone mode")
	}
}

func (p *pilot) scan(ctx context.Context, in Scan) (Page, error) {
	if !literal(in.Prefix) {
		return Page{}, errPrefix
	}
	return p.query(ctx, in.Name, in.Prefix, policy.Scan, func(ctx context.Context, c *redis.Client, r record) (Page, error) {
		pos, err := p.pages.start(in.Cursor, cursorBinding{revision: r.Revision, kind: "scan", key: in.Prefix})
		if err != nil {
			return Page{}, err
		}
		conn := c.Conn()
		defer conn.Close()
		if err := requireStandaloneScan(ctx, conn); err != nil {
			return Page{}, err
		}
		// COUNT is advisory. Keep the cursor at the first unvisited slot on
		// time or quota exhaustion, even after an entirely empty batch.
		until := time.Now().Add(100 * time.Millisecond)
		for i := 0; len(pos.pending) == 0 && i < 8; i++ {
			if i > 0 && (pos.next == 0 || time.Now().After(until) || !admission.More(ctx, in.Name, "scan")) {
				break
			}
			pos.pending, pos.next, err = conn.Scan(ctx, pos.next, in.Prefix+"*", 64).Result()
			if err != nil {
				return Page{}, classify(err)
			}
		}
		var out result.KeyList
		budget := chunk
		for len(pos.pending) > 0 && len(out.Keys)+out.Skipped < pageItems {
			k := pos.pending[0]
			if !strings.HasPrefix(k, in.Prefix) {
				return Page{}, errPrefix
			}
			if !validName(k) {
				out.Skipped++
				pos.pending = pos.pending[1:]
				continue
			}
			if len(k) > budget {
				break
			}
			out.Keys = append(out.Keys, k)
			budget -= len(k)
			pos.pending = pos.pending[1:]
		}
		return p.pages.finish(out.Page(), pos), nil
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

func encodeValue(s string) (string, bool) {
	if utf8.ValidString(s) {
		return s, false
	}
	return base64.StdEncoding.EncodeToString([]byte(s)), true
}
func validName(s string) bool { return len(s) <= 512 && utf8.ValidString(s) }

// GETRANGE includes one byte of lookahead. Leave a partial rune for the
// next page and always advance by the exact number of bytes delivered.
func textChunk(v string) string {
	if !utf8.RuneStart(v[chunk]) {
		for i := chunk - 1; i > chunk-utf8.UTFMax; i-- {
			if utf8.RuneStart(v[i]) {
				if !utf8.FullRuneInString(v[i:chunk]) {
					return v[:i]
				}
				break
			}
		}
	}
	return v[:chunk]
}

func (p *pilot) read(ctx context.Context, in Read) (Page, error) {
	return p.readPage(ctx, readOptions{Read: in})
}

func (p *pilot) readPage(ctx context.Context, in readOptions) (Page, error) {
	if in.FieldPages && in.Field == "" {
		return Page{}, errors.New("field_pages requires a selected Hash field")
	}
	if in.FieldsOnly && in.Field != "" {
		return Page{}, errors.New("fields_only cannot select a field")
	}
	if in.StreamCount < 0 || in.StreamCount > pageItems {
		return Page{}, errInvalid
	}
	if len(in.Field) > 512 {
		return Page{}, errFieldName
	}
	return p.query(ctx, in.Name, in.Key, policy.Read, func(ctx context.Context, c *redis.Client, r record) (Page, error) {
		kind, err := c.Type(ctx, in.Key).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		pos, err := p.pages.start(in.Cursor, cursorBinding{revision: r.Revision, kind: kind, key: in.Key, field: in.Field, fieldPages: in.FieldPages, fieldsOnly: in.FieldsOnly, streamCount: in.StreamCount})
		if err != nil {
			return Page{}, err
		}
		if in.FieldsOnly && kind != "hash" {
			return Page{}, errFieldType
		}
		if in.StreamCount > 0 && kind != "stream" {
			return Page{}, errors.New("stream_count requires a Stream")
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
				return verifyEmpty(ctx, c, in.Key, result.String(v, false))
			}
			pos.next = 0
			if len(v) > chunk {
				v = textChunk(v)
				pos.next = uint64(offset + int64(len(v)))
			}
			text, binary := encodeValue(v)
			return p.pages.finish(result.String(text, binary), pos), nil
		case "hash":
			if in.FieldPages {
				return p.fieldPage(ctx, c, in.Read, pos)
			}
			return p.readHash(ctx, c, in.Read, pos)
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
	var out result.Hash
	if in.Field != "" {
		n, err := c.HStrLen(ctx, in.Key, in.Field).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		if n > wire.MaxField {
			return Page{}, errPagingLimit
		}
		if n > chunk {
			return Page{}, errFieldValue
		}
		v, err := c.HGet(ctx, in.Key, in.Field).Result()
		if errors.Is(err, redis.Nil) {
			return verifyEmpty(ctx, c, in.Key, out.Page())
		}
		if err != nil {
			return Page{}, classify(err)
		}
		pos.pending = []string{in.Field, v}
	} else if len(pos.pending) == 0 {
		var err error
		pos.pending, pos.next, err = hashBatch(ctx, c, in.Key, pos.next, pos.fieldsOnly)
		if err != nil {
			return Page{}, classify(err)
		}
	}
	if len(pos.pending) == 0 && pos.next == 0 {
		return verifyEmpty(ctx, c, in.Key, out.Page())
	}
	budget := chunk
	stride := 2
	if pos.fieldsOnly {
		stride = 1
	}
	if len(pos.pending)%stride != 0 {
		return Page{}, errRedis
	}
	for len(pos.pending) > 0 && len(out.Entries)+len(out.Fields)+out.Skipped < pageItems {
		k := pos.pending[0]
		var v string
		if !pos.fieldsOnly {
			v = pos.pending[1]
		}
		if !validName(k) || len(v) > chunk {
			if in.Field != "" {
				return Page{}, errFieldValue
			}
			out.Skipped++
			pos.pending = pos.pending[stride:]
			continue
		}
		if len(out.Entries)+len(out.Fields) > 0 && len(k)+len(v) > budget {
			break
		}
		if pos.fieldsOnly {
			out.Fields = append(out.Fields, k)
		} else {
			value, binary := encodeValue(v)
			out.Entries = append(out.Entries, Entry{Field: k, Value: value, Base64: binary})
		}
		budget -= len(k) + len(v)
		pos.pending = pos.pending[stride:]
	}
	return p.pages.finish(out.Page(), pos), nil
}

// Prefer NOVALUES. Older servers reject that option with a syntax error.
// Never retry an ACL failure or retain values in a names-only cursor.
func hashBatch(ctx context.Context, c *redis.Client, key string, cursor uint64, names bool) ([]string, uint64, error) {
	if names {
		fields, next, err := c.HScanNoValues(ctx, key, cursor, "", pageItems).Result()
		if err == nil || err.Error() != "ERR syntax error" {
			return fields, next, err
		}
	}
	pairs, next, err := c.HScan(ctx, key, cursor, "", pageItems).Result()
	if !names || err != nil {
		return pairs, next, err
	}
	if len(pairs)%2 != 0 {
		return nil, 0, errRedis
	}
	fields := make([]string, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		fields = append(fields, pairs[i])
	}
	return fields, next, nil
}
