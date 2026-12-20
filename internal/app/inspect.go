package app

import (
	"context"

	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/diagnosis"
	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/result"
)

type inspectOptions struct {
	Inspect
	Checks diagnosis.Checks `json:"checks,omitempty"`
}

func (p *pilot) inspect(ctx context.Context, in KeyInput) (Page, error) {
	return p.inspectChecked(ctx, in, diagnosis.Checks{})
}

func (p *pilot) inspectChecked(ctx context.Context, in KeyInput, checks diagnosis.Checks) (Page, error) {
	op := policy.Inspect
	if checks.Encoding != "" {
		op = policy.Read
	}
	return p.query(ctx, in.Name, in.Key, op, func(ctx context.Context, c *redis.Client, _ record) (Page, error) {
		out, err := metadata(ctx, c, in)
		if err != nil || checks == (diagnosis.Checks{}) {
			return out, err
		}
		f := checks.Evaluate(out.Type, out.TTL)
		if checks.Encoding != "" && out.Type == "string" && out.Length != nil && *out.Length <= chunk {
			value, e := c.GetRange(ctx, in.Key, 0, chunk).Result()
			if e != nil {
				return Page{}, classify(e)
			}
			f.Encoding = checks.CheckValue(value, *out.Length)
			if value == "" {
				checked, e := verifyEmpty(ctx, c, in.Key, out)
				if e != nil {
					return Page{}, e
				}
				if checked.Type == "none" {
					out = checked
					f = checks.Evaluate("none", nil)
				}
			}
		}
		out.Findings = []diagnosis.Finding{f}
		return out, nil
	})
}

func metadata(ctx context.Context, c *redis.Client, in KeyInput) (Page, error) {
	kind, err := c.Type(ctx, in.Key).Result()
	if err != nil {
		return Page{}, classify(err)
	}
	out := result.Metadata{Type: kind}
	if kind == "none" {
		return out.Page(), nil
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
		return out.Page(), nil
	}
	if err != nil {
		if kind != "hash" && kind != "string" && classify(err) == errACL {
			return out.Page(), nil
		}
		return Page{}, classify(err)
	}
	out.Length = &n
	if n == 0 {
		return verifyEmpty(ctx, c, in.Key, out.Page())
	}
	return out.Page(), nil
}
