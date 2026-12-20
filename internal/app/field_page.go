package app

import (
	"context"
	"errors"

	"github.com/diandian921/RedisPilot/internal/wire"
	"github.com/redis/go-redis/v9"
)

var errPagingLimit = errors.New("selected Hash field exceeds 128 KiB paging limit")

// HMGET has no range option. Snapshot one explicitly selected field once
// and share its backing bytes across the bounded, session-local cursor chain.
func (p *pilot) fieldPage(ctx context.Context, c *redis.Client, in Read, pos position) (Page, error) {
	if len(pos.pending) == 0 {
		n, err := c.HStrLen(ctx, in.Key, in.Field).Result()
		if err != nil {
			return Page{}, classify(err)
		}
		if n > wire.MaxField {
			return Page{}, errPagingLimit
		}
		values, err := c.Do(ctx, "HMGET", in.Key, in.Field).Slice()
		if err != nil {
			return Page{}, classify(err)
		}
		if len(values) != 1 {
			return Page{}, errRedis
		}
		if values[0] == nil {
			return verifyEmpty(ctx, c, in.Key, Page{Type: "hash"})
		}
		s, ok := values[0].(string)
		if !ok || int64(len(s)) != n {
			return Page{}, errors.New("hash field changed during read")
		}
		pos.pending = []string{s}
	}
	s := pos.pending[0]
	pos.pending = nil
	if len(s) > chunk {
		part := textChunk(s)
		pos.pending = []string{s[len(part):]}
		s = part
	}
	v, binary := encodeValue(s)
	return p.pages.finish(Page{Type: "hash", Entries: []Entry{{Field: in.Field, Value: v, Base64: binary}}}, pos), nil
}
