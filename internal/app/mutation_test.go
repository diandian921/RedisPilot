package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/policy"
)

func lab(t *testing.T) (*pilot, *redis.Client, Connection, deployment) {
	t.Helper()
	p := local(t, filepath.Join(t.TempDir(), "state"), nil)
	addr := fixture(t, "")
	c := seed(t, addr, 1, "")
	r := newRecord(Connection{Name: "lab", Address: addr, DB: 1, Prefix: "d:", Auth: "none"}, "")
	saved, err := p.create(t.Context(), r, "", false)
	check(t, err)
	return p, c, saved, deployment{writeID: saved.ID, deleteID: saved.ID, interactive: true, manage: true}
}
func helperClient(t *testing.T, cmd *exec.Cmd, handler func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) *mcp.ClientSession {
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "isolated", Version: "1"}, &mcp.ClientOptions{ElicitationHandler: handler})
	s, err := client.Connect(t.Context(), &mcp.CommandTransport{Command: cmd}, nil)
	check(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

// gate:test once-and-permanent
func TestOnceAndPermanent(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	p := local(t, dir, nil)
	addr := fixture(t, "")
	c := seed(t, addr, 1, "")
	r := newRecord(Connection{Name: "lab", Address: addr, DB: 1, Prefix: "d:", Auth: "none"}, "")
	_, err := p.create(ctx, r, "", false)
	check(t, err)
	id := Identity{r.Name, r.Revision}
	for _, k := range []string{"d:a", "d:b"} {
		check(t, c.Set(ctx, k, "v", time.Minute).Err())
	}
	args := []string{"serve", "-manage", "-interactive", "-allow-delete", r.ID, "-allow-write", r.ID}
	var mu sync.Mutex
	mode, prior := "accept", ""
	codePattern := regexp.MustCompile("type ([a-f0-9]{8})[.]")
	handler := func(ctx context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		mu.Lock()
		defer mu.Unlock()
		msg := req.Params.Message
		code := codePattern.FindStringSubmatch(msg)
		if len(code) != 2 || !strings.Contains(msg, "DB=1") || !strings.Contains(msg, r.ID) || !strings.Contains(msg, r.Revision) {
			return nil, errInvalid
		}
		res := &mcp.ElicitResult{Action: "accept"}
		switch mode {
		case "accept":
			if !strings.Contains(msg, `key="d:a"`) {
				return nil, errInvalid
			}
			prior = code[1]
			res.Content = map[string]any{"confirmation": prior}
		case "permanent":
			if !strings.Contains(msg, "PERMANENT") || !strings.Contains(msg, `to "write"`) {
				return nil, errInvalid
			}
			res.Content = map[string]any{"confirmation": code[1]}
		case "replay":
			res.Content = map[string]any{"confirmation": prior}
		case "empty":
		default:
			res.Action = mode
		}
		return res, nil
	}
	setMode := func(v string) { mu.Lock(); mode = v; mu.Unlock() }
	s := helperClient(t, process(dir, args...), handler)
	var result MutationResult
	check(t, call(ctx, s, "delete", Delete{id, "d:a"}, &result))
	if !result.Applied || c.Exists(ctx, "d:a").Val() != 0 {
		t.Fatal("not deleted")
	}
	check(t, c.Set(ctx, "d:a", "new", time.Minute).Err())
	other := helperClient(t, process(dir, args...), handler)
	for _, m := range []string{"replay", "decline", "cancel", "empty"} {
		setMode(m)
		for _, sess := range []*mcp.ClientSession{s, other} {
			for _, k := range []string{"d:a", "d:b"} {
				if call(ctx, sess, "delete", Delete{id, k}, &result) == nil {
					t.Fatal("unexpected approval", m, k)
				}
			}
		}
	}
	if c.Exists(ctx, "d:a", "d:b").Val() != 2 {
		t.Fatal("rejected request changed data")
	}
	if call(ctx, s, "write", Write{Identity: id, Action: "delete", Key: "d:a"}, &result) == nil {
		t.Fatal("write deleted")
	}
	stored, err := p.db.get(ctx, r.Name, false)
	check(t, err)
	if stored.Access != defaultAccess {
		t.Fatal("single use changed access")
	}
	setMode("permanent")
	var granted Connection
	check(t, call(ctx, s, "change_access", AccessChange{id, "write"}, &granted))
	if granted.Revision == id.Revision || granted.Access != "write" {
		t.Fatal(granted)
	}
	check(t, s.Close())
	fresh := helperClient(t, process(dir, args...), nil)
	id.Revision = granted.Revision
	before := c.PExpireTime(ctx, "d:a").Val()
	check(t, call(ctx, fresh, "write", Write{Identity: id, Action: "set", Key: "d:a", Value: "after"}, &result))
	if c.Get(ctx, "d:a").Val() != "after" || c.PExpireTime(ctx, "d:a").Val() != before {
		t.Fatal("SET lost TTL")
	}
	if call(ctx, fresh, "delete", Delete{id, "d:a"}, &result) == nil {
		t.Fatal("inherited delete right")
	}
	if process(dir, "delete", "-name", r.Name, "-revision", id.Revision, "-key", "d:a", "-allow-delete", r.ID).Run() == nil {
		t.Fatal("CLI escalation")
	}
	cmd := process(dir, "write", "-name", r.Name, "-revision", id.Revision, "-allow-write", r.ID, "-key", "d:a")
	cmd.Stdin = strings.NewReader("cli")
	check(t, cmd.Run())
	if c.Get(ctx, "d:a").Val() != "cli" {
		t.Fatal("CLI persistent permission")
	}
}

// gate:test policy-boundaries
func TestPolicyBoundaries(t *testing.T) {
	p, c, r, d := lab(t)
	ctx := t.Context()
	check(t, c.HSet(ctx, "d:h", "amount", "1").Err())
	check(t, c.Expire(ctx, "d:h", time.Minute).Err())
	before := c.PExpireTime(ctx, "d:h").Val()
	w := Write{Identity: Identity{r.Name, r.Revision}, Action: "hset", Field: "amount", Key: "d:h", Value: "2"}
	yes := func(context.Context, string) bool { return true }
	noAsk := func(context.Context, string) bool { t.Fatal("unexpected form"); return true }
	for _, bad := range []deployment{{}, {writeID: r.ID}, {interactive: true, writeID: "different"}} {
		if _, err := p.mutate(ctx, bad, w, noAsk); !errors.Is(err, errDenied) {
			t.Fatal(err)
		}
	}
	for _, k := range []string{"d:*", "d:foo?", "other:h", "d:[all]"} {
		copy := w
		copy.Key = k
		if _, err := p.mutate(ctx, d, copy, noAsk); err == nil {
			t.Fatal("key bypass")
		}
	}
	if _, err := p.mutate(ctx, d, Write{Identity: w.Identity, Key: w.Key, Action: "expire"}, noAsk); err == nil {
		t.Fatal("expire bypass")
	}
	if _, err := p.mutate(ctx, d, Write{Identity: w.Identity, Key: w.Key, Action: "set"}, yes); !errors.Is(err, errType) {
		t.Fatal(err)
	}
	if _, err := p.mutate(ctx, d, w, yes); err != nil {
		t.Fatal(err)
	}
	if c.HGet(ctx, w.Key, w.Field).Val() != "2" || before != c.PExpireTime(ctx, w.Key).Val() {
		t.Fatal("HSET lost TTL")
	}
	w.Value = "3"
	_, err := p.mutate(ctx, d, w, func(ctx context.Context, msg string) bool {
		_, e := p.update(ctx, Update{w.Identity, "changed"})
		check(t, e)
		return true
	})
	if !errors.Is(err, errConflict) {
		t.Fatal("stale request", err)
	}
	updated, err := p.db.get(ctx, r.Name, false)
	check(t, err)
	lockedConn, err := p.changeAccess(ctx, d, AccessChange{Identity{r.Name, updated.Revision}, locked}, yes)
	check(t, err)
	w.Revision = lockedConn.Revision
	if _, err = p.removeFromMCP(ctx, w.Identity); !errors.Is(err, errDenied) {
		t.Fatal("MCP removed lock", err)
	}
	if _, err = p.mutate(ctx, d, w, noAsk); !errors.Is(err, errDenied) {
		t.Fatal("explicit read only", err)
	}
	alias := newRecord(Connection{Name: "alias", DB: r.DB, Address: r.Address, Prefix: "d:", Auth: "none"}, "")
	_, err = p.create(ctx, alias, "", false)
	check(t, err)
	w.Identity = Identity{alias.Name, alias.Revision}
	d.writeID = alias.ID
	if _, err = p.mutate(ctx, d, w, yes); !errors.Is(err, errDenied) {
		t.Fatal("alias bypass", err)
	}
	if c.HGet(ctx, w.Key, w.Field).Val() != "2" {
		t.Fatal("denied request changed data")
	}
}

// gate:test redis-acl
func TestRedisACL(t *testing.T) {
	p, c, r, d := lab(t)
	ctx := t.Context()
	check(t, c.Set(ctx, "d:test", "v", time.Minute).Err())
	check(t, c.Do(ctx, "ACL", "SETUSER", "default", "-del", "-set", "-hset").Err())
	for _, action := range []policy.Action{policy.Delete, policy.Set} {
		_, err := p.mutate(ctx, d, Write{Identity: Identity{r.Name, r.Revision}, Key: "d:test", Action: action}, func(context.Context, string) bool { return true })
		if !errors.Is(err, errACL) {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if c.Get(ctx, "d:test").Val() != "v" {
		t.Fatal("ACL bypass")
	}
}

// gate:test challenge-binding
func TestChallengeBinding(t *testing.T) {
	q := challenges[Write]{items: map[string]challenge[Write]{}}
	s, other := new(mcp.ServerSession), new(mcp.ServerSession)
	input := Write{Identity: Identity{"a", "v1"}, Key: "d:key", Action: "set", Value: "123"}
	for _, mode := range []string{"session", "target", "key", "value", "revision", "expired", "valid"} {
		challenge := q.issue(s, input, "fixture")
		token := challenge.RequestState
		ch := q.items[token]
		answers := mcp.InputResponseMap{"approval": &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirmation": ch.code}}}
		who, in := s, input
		switch mode {
		case "session":
			who = other
		case "target":
			in.Name = "b"
		case "key":
			in.Key = "d:other"
		case "value":
			in.Value = "124"
		case "revision":
			in.Revision = "v2"
		case "expired":
			ch.until = time.Now().Add(-time.Second)
			q.items[token] = ch
		}
		if q.consume(who, in, token, answers) != (mode == "valid") || q.consume(s, input, token, answers) {
			t.Fatal("unexpected confirmation", mode)
		}
	}
}

// gate:test unknown-outcome-not-replayed
func TestUnknownOutcomeNotReplayed(t *testing.T) {
	ctx := t.Context()
	p, c, r, d := lab(t)
	check(t, c.Set(ctx, "d:once", "initial", time.Minute).Err())
	pool, err := p.client(ctx, record{Connection: r})
	check(t, err)
	hook := &lostReply{}
	pool.AddHook(hook)
	_, err = p.mutate(ctx, d, Write{Identity: Identity{r.Name, r.Revision}, Key: "d:once", Action: "delete"}, func(context.Context, string) bool { return true })
	if !errors.Is(err, errUnknown) || hook.count != 1 || c.Exists(ctx, "d:once").Val() != 0 {
		t.Fatal("uncertain outcome replayed or misreported", err, hook.count)
	}
}

type lostReply struct{ count int }

func (*lostReply) DialHook(next redis.DialHook) redis.DialHook { return next }
func (*lostReply) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *lostReply) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		if cmd.Name() == "del" && err == nil {
			h.count++
			return errors.New("lost response")
		}
		return err
	}
}
