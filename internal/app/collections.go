package app

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
)

// Score stays textual to preserve Redis infinities and precision.
type Item struct {
	Value  string `json:"value"`
	Base64 bool   `json:"base64,omitempty"`
	Score  string `json:"score,omitempty"`
}

func (p *pilot) collection(ctx context.Context, c *redis.Client, key string, pos position) (Page, error) {
	out := Page{Type: pos.kind}
	if pos.kind == "stream" {
		return p.stream(ctx, c, key, pos)
	}
	var err error
	stride := 1
	offset := int64(pos.next)
	switch pos.kind {
	case "set":
		if len(pos.pending) == 0 {
			pos.pending, pos.next, err = c.SScan(ctx, key, pos.next, "", pageItems).Result()
		}
	case "list":
		pos.pending, err = c.LRange(ctx, key, offset, offset+pageItems).Result()
	case "zset":
		stride = 2
		pos.pending, err = c.Do(ctx, "ZRANGE", key, offset, offset+pageItems, "WITHSCORES").StringSlice()
	}
	if err != nil {
		return Page{}, classify(err)
	}
	if len(pos.pending)%stride != 0 {
		return Page{}, errRedis
	}
	budget := chunk
	for len(pos.pending) > 0 && len(out.Items) < pageItems {
		v := pos.pending[0]
		item := Item{}
		if stride == 2 {
			item.Score = pos.pending[1]
		}
		size := len(v) + len(item.Score)
		if size > budget {
			if len(out.Items) == 0 {
				return Page{}, errBudget
			}
			break
		}
		item.Value, item.Base64 = encodeValue(v)
		out.Items = append(out.Items, item)
		budget -= size
		pos.pending = pos.pending[stride:]
	}
	if pos.kind != "set" {
		pos.next = 0
		if len(pos.pending) > 0 {
			pos.next = uint64(offset) + uint64(len(out.Items))
		}
		pos.pending = nil
	}
	if len(out.Items) == 0 && pos.next == 0 {
		return verifyEmpty(ctx, c, key, out)
	}
	return p.pages.finish(out, pos), nil
}

// Fetch one entry plus a lookahead. The inclusive next ID also works on
// Redis 5. Decode pairs directly: map conversion loses repeated field names.
func (p *pilot) stream(ctx context.Context, c *redis.Client, key string, pos position) (Page, error) {
	start := "-"
	if len(pos.pending) > 0 {
		start = pos.pending[0]
	}
	rows, err := c.Do(ctx, "XRANGE", key, start, "+", "COUNT", 2).Slice()
	if err != nil {
		return Page{}, classify(err)
	}
	out := Page{Type: "stream"}
	if len(rows) == 0 {
		return verifyEmpty(ctx, c, key, out)
	}
	pos.pending = nil
	for i, v := range rows {
		row, ok := v.([]any)
		if !ok || len(row) != 2 {
			return Page{}, errRedis
		}
		id, ok := row[0].(string)
		if !ok || id == "" || len(id) > 64 || !utf8.ValidString(id) {
			return Page{}, errRedis
		}
		if i == 1 {
			pos.pending = []string{id}
			break
		}
		out.StreamID = id
		pairs, ok := row[1].([]any)
		if !ok || len(pairs)%2 != 0 {
			return Page{}, errRedis
		}
		if len(pairs) > 2*pageItems {
			return Page{}, errBudget
		}
		budget := chunk
		for j := 0; j < len(pairs); j += 2 {
			k, ok := pairs[j].(string)
			v, valid := pairs[j+1].(string)
			if !ok || !valid || !utf8.ValidString(k) || len(k) > 512 || len(k)+len(v) > budget {
				return Page{}, errBudget
			}
			value, binary := encodeValue(v)
			out.Entries = append(out.Entries, Entry{k, value, binary})
			budget -= len(k) + len(v)
		}
	}
	return p.pages.finish(out, pos), nil
}

var errFieldType = errors.New("field requires a Hash")
