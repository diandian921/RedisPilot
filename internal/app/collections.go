package app

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/result"
	"github.com/diandian921/RedisPilot/internal/wire"
)

func (p *pilot) collection(ctx context.Context, c *redis.Client, key string, pos position) (Page, error) {
	if pos.kind == "stream" {
		return p.stream(ctx, c, key, pos)
	}
	out := result.Collection{Type: pos.kind}
	var err error
	stride := 1
	offset := int64(pos.next)
	single := false
	if pos.kind == "list" {
		if len(pos.pending) == 0 && !pos.skipTail {
			pos.pending, err = c.LRange(ctx, key, offset, offset+wire.ListWindow-1).Result()
			pos.next = 0
			var limit *wire.ListLimit
			if errors.As(err, &limit) {
				err = nil
				pos.pending, pos.skipTail = limit.Prefix, limit.Skip
				if limit.More {
					pos.next = uint64(offset) + uint64(len(pos.pending))
					if limit.Skip {
						pos.next++
					}
				}
			} else if len(pos.pending) > pageItems {
				pos.next = uint64(offset) + pageItems
				pos.pending = pos.pending[:pageItems]
			}
		}
	} else if pos.kind == "set" {
		if len(pos.pending) == 0 {
			pos.pending, pos.next, err = c.SScan(ctx, key, pos.next, "", pageItems).Result()
		}
	} else {
		// For indexed collections, isolate a failed batch before advancing by
		// rank. A scan cursor cannot be inferred this way.
		fetch := func(end int64) ([]string, error) {
			stride = 2
			return c.Do(ctx, "ZRANGE", key, offset, end, "WITHSCORES").StringSlice()
		}
		pos.pending, err = fetch(offset + pageItems)
		if errors.Is(err, errBudget) {
			single = true
			pos.pending, err = fetch(offset)
			if errors.Is(err, errBudget) {
				out.Skipped = 1
				pos.next++
				pos.pending = nil
				return p.pages.finish(out.Page(), pos), nil
			}
		}
	}
	if err != nil {
		return Page{}, classify(err)
	}
	if len(pos.pending)%stride != 0 {
		return Page{}, errRedis
	}
	budget := chunk
	for len(pos.pending) > 0 && len(out.Items)+out.Skipped < pageItems {
		v := pos.pending[0]
		item := Item{}
		if stride == 2 {
			item.Score = pos.pending[1]
		}
		size := len(v) + len(item.Score)
		if size > chunk {
			out.Skipped++
		} else {
			if size > budget {
				break
			}
			item.Value, item.Base64 = encodeValue(v)
			out.Items = append(out.Items, item)
			budget -= size
		}
		pos.pending = pos.pending[stride:]
	}
	consumed := len(out.Items) + out.Skipped
	if pos.skipTail && len(pos.pending) == 0 && consumed < pageItems {
		out.Skipped++
		consumed++
		pos.skipTail = false
	}
	if pos.kind == "zset" {
		pos.next = 0
		if len(pos.pending) > 0 || single && consumed > 0 {
			pos.next = uint64(offset) + uint64(consumed)
		}
		pos.pending = nil
	}
	if consumed == 0 && pos.next == 0 {
		return verifyEmpty(ctx, c, key, out.Page())
	}
	return p.pages.finish(out.Page(), pos), nil
}

func streamID(id string) (uint64, uint64, error) {
	a, b, ok := strings.Cut(id, "-")
	ms, e := strconv.ParseUint(a, 10, 64)
	seq, f := strconv.ParseUint(b, 10, 64)
	if !ok || e != nil || f != nil {
		return 0, 0, errRedis
	}
	return ms, seq, nil
}

// Redis 5 only accepts inclusive starts. After an isolated read there is
// no lookahead ID, so resume from the smallest strictly greater ID.
func resumeStream(pos *position, start string, ms, seq uint64) error {
	if start != "-" {
		a, b, err := streamID(start)
		if err != nil || ms < a || ms == a && seq < b {
			return errRedis
		}
	}
	pos.pending = nil
	if seq == math.MaxUint64 {
		if ms == math.MaxUint64 {
			return nil
		}
		ms++
		seq = 0
	} else {
		seq++
	}
	pos.pending = []string{strconv.FormatUint(ms, 10) + "-" + strconv.FormatUint(seq, 10)}
	return nil
}

func streamEntries(raw any) ([]Entry, int, error) {
	pairs, ok := raw.([]any)
	if !ok || len(pairs)%2 != 0 || len(pairs) == 0 {
		return nil, 0, errRedis
	}
	if len(pairs) > 2*pageItems {
		return nil, 0, errRecordLimit
	}
	entries := make([]Entry, 0, len(pairs)/2)
	size := 0
	for j := 0; j < len(pairs); j += 2 {
		k, ok := pairs[j].(string)
		v, valid := pairs[j+1].(string)
		if !ok || !valid {
			return nil, 0, errRedis
		}
		size += len(k) + len(v)
		if !validName(k) || size > chunk {
			return nil, 0, errRecordLimit
		}
		value, binary := encodeValue(v)
		entries = append(entries, Entry{Field: k, Value: value, Base64: binary})
	}
	return entries, size, nil
}

func (p *pilot) stream(ctx context.Context, c *redis.Client, key string, pos position) (Page, error) {
	start := "-"
	if len(pos.pending) > 0 {
		start = pos.pending[0]
	}
	pos.pending = nil
	var out result.Stream
	count := max(1, pos.streamCount)
	fetch := func(n int) ([]any, error) { return c.Do(ctx, "XRANGE", key, start, "+", "COUNT", n).Slice() }
	rows, err := fetch(count + 1)
	single := errors.Is(err, errBudget)
	if single {
		rows, err = fetch(1)
		var limit *wire.StreamLimit
		if errors.As(err, &limit) {
			if e := resumeStream(&pos, start, limit.Millis, limit.Seq); e != nil {
				return Page{}, e
			}
			out.Skipped = 1
			return p.pages.finish(out.Page(), pos), nil
		}
	}
	if err != nil {
		return Page{}, classify(err)
	}
	if len(rows) == 0 {
		return verifyEmpty(ctx, c, key, out.Page())
	}
	budget, fields := chunk, pageItems
	for i, v := range rows {
		row, ok := v.([]any)
		if !ok || len(row) != 2 {
			return Page{}, errRedis
		}
		id, ok := row[0].(string)
		ms, seq, e := streamID(id)
		if !ok || e != nil {
			return Page{}, errRedis
		}
		if i == count {
			pos.pending = []string{id}
			break
		}
		if single {
			if e = resumeStream(&pos, start, ms, seq); e != nil {
				return Page{}, e
			}
		}
		entries, size, e := streamEntries(row[1])
		if errors.Is(e, errRecordLimit) {
			out.Skipped++
			continue
		}
		if e != nil {
			return Page{}, e
		}
		if size > budget || len(entries) > fields {
			pos.pending = []string{id}
			break
		}
		budget -= size
		fields -= len(entries)
		if pos.streamCount == 0 {
			out.StreamID, out.Entries = id, entries
		} else {
			out.Records = append(out.Records, StreamRecord{StreamID: id, Entries: entries})
		}
	}
	return p.pages.finish(out.Page(), pos), nil
}

var errRecordLimit = errors.New("stream record exceeds field or byte limit")
var errFieldType = errors.New("field requires a Hash")
