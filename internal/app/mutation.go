// gate:file mutation
package app

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/policy"
)

const (
	defaultAccess = "default"
	locked        = "read-only"
)

var (
	errDenied  = errors.New("operation not permitted by deployment, connection or approval")
	errUnknown = errors.New("operation outcome unknown, inspect the key and do not replay")
	errType    = errors.New("write requires an existing key of the matching type")
	errACL     = errors.New("operation denied by Redis")
)

// The launcher's ceilings use stable connection IDs. Re-adding an alias cannot
// transfer these rights. One-time consent is never returned as a bearer token.
type deployment struct {
	writeID, deleteID                   string
	interactive, manage, noSkill, audit bool
}

// gate:function allows
func (d deployment) allows(id string, action policy.Action) bool {
	if id == "" {
		return false
	}
	switch action {
	case policy.Delete:
		return id == d.deleteID
	case policy.Set, policy.HSet:
		return id == d.writeID
	}
	return false
}

// gate:function mode
func (d deployment) mode(c Connection, action policy.Action) string {
	if c.Access == locked || !d.allows(c.ID, action) {
		return "disabled"
	}
	if permitted(c.Access, action) {
		return "persistent"
	}
	if d.interactive {
		return "confirm"
	}
	return "disabled"
}

// Removing a protected entry could silently lift a block on a second alias.
func (p *pilot) removeFromMCP(ctx context.Context, id Identity) (Connection, error) {
	r, err := p.db.get(ctx, id.Name, false)
	if err != nil && !errors.Is(err, errMissing) {
		return Connection{}, err
	}
	if r.Access == locked {
		return Connection{}, errDenied
	}
	return p.remove(ctx, id)
}

type Write struct {
	Identity
	Key    string        `json:"key"`
	Action policy.Action `json:"action" jsonschema:"set or hset"`
	Field  string        `json:"field,omitempty"`
	Value  string        `json:"value"`
}
type Delete struct {
	Identity
	Key string `json:"key"`
}
type AccessChange struct {
	Identity
	Access string `json:"access" jsonschema:"default, read-only, write, delete or write-delete"`
}
type MutationResult struct {
	Applied bool `json:"applied"`
}
type confirm func(context.Context, string) bool

func permitted(access string, action policy.Action) bool {
	if action == policy.Delete {
		return access == "delete" || access == "write-delete"
	}
	return access == "write" || access == "write-delete"
}
func target(r record) string {
	return fmt.Sprintf("connection=%q id=%q address=%q DB=%d user=%q prefix=%q revision=%q", r.Name, r.ID, r.Address, r.DB, r.Username, r.Prefix, r.Revision)
}

// gate:function change-access
func (p *pilot) changeAccess(ctx context.Context, d deployment, in AccessChange, ask confirm) (Connection, error) {
	if !p.canManage() || p.role != "" && !p.role.CanWrite() {
		return Connection{}, errDenied
	}
	r, err := p.db.get(ctx, in.Name, false)
	if err != nil {
		return Connection{}, err
	}
	if in.Revision != r.Revision {
		return Connection{}, errConflict
	}
	if r.PrivatePlaintext || !d.manage || !d.interactive || ask == nil || (r.ID != d.writeID && r.ID != d.deleteID) {
		return Connection{}, errDenied
	}
	switch in.Access {
	case defaultAccess, locked, "write", "delete", "write-delete":
	default:
		return Connection{}, errInvalid
	}
	if permitted(in.Access, policy.Set) && !d.allows(r.ID, policy.Set) || permitted(in.Access, policy.Delete) && !d.allows(r.ID, policy.Delete) {
		return Connection{}, errDenied
	}
	if !ask(ctx, fmt.Sprintf("PERMANENT access change for all sessions: %s from %q to %q", target(r), r.Access, in.Access)) {
		return Connection{}, errDenied
	}
	updated, err := p.db.changeAccess(ctx, r, in.Access)
	if err != nil {
		return Connection{}, err
	}
	p.evict(r.Name, in.Revision)
	return updated, nil
}

// gate:function mutate
func (p *pilot) mutate(ctx context.Context, d deployment, w Write, ask confirm) (MutationResult, error) {
	if !literal(w.Key) || len(w.Key) > 512 || len(w.Value) > chunk || len(w.Field) > 512 || !utf8.ValidString(w.Value) ||
		!utf8.ValidString(w.Field) || (w.Action == policy.HSet) != (w.Field != "") || w.Action == policy.Delete && w.Value != "" {
		return MutationResult{}, errInvalid
	}
	r, err := p.authorize(ctx, w.Name, w.Key, w.Action)
	if err != nil {
		return MutationResult{}, err
	}
	if r.Revision != w.Revision {
		return MutationResult{}, errConflict
	}
	mode := d.mode(r.Connection, w.Action)
	if mode == "disabled" {
		return MutationResult{}, errDenied
	}
	if mode == "confirm" {
		msg := fmt.Sprintf("ONCE %s %s key=%q field=%q value=%q", w.Action, target(r), w.Key, w.Field, w.Value)
		if ask == nil || !ask(ctx, msg) {
			return MutationResult{}, errDenied
		}
	}
	// No database lock or Redis request while waiting for a person. Serialize
	// the final revision check against local revocation until dispatch finishes.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := p.client(ctx, r)
	if err != nil {
		return MutationResult{}, err
	}
	return p.db.withCurrent(ctx, r, w.Key, func() (MutationResult, error) { return applyMutation(ctx, c, w) })
}

// gate:function apply-mutation
func applyMutation(ctx context.Context, c *redis.Client, w Write) (MutationResult, error) {
	var sent, applied bool
	var err error
	if w.Action == policy.Delete {
		sent = true
		var n int64
		n, err = c.Del(ctx, w.Key).Result()
		applied = n == 1
	} else {
		// WATCH prevents a concurrent expiry or type change from recreating an
		// expired key, or replacing a Hash with a String. No transaction retries.
		err = c.Watch(ctx, func(tx *redis.Tx) error {
			kind, err := tx.Type(ctx, w.Key).Result()
			if err != nil {
				return err
			}
			if !(w.Action == policy.Set && kind == "string" || w.Action == policy.HSet && kind == "hash") {
				return errType
			}
			var set *redis.BoolCmd
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				sent = true
				if w.Action == policy.Set {
					set = pipe.SetXX(ctx, w.Key, w.Value, redis.KeepTTL)
				} else {
					pipe.HSet(ctx, w.Key, w.Field, w.Value)
				}
				return nil
			})
			applied = err == nil && (set == nil || set.Val())
			return err
		}, w.Key)
	}
	if err == nil {
		return MutationResult{Applied: applied}, nil
	}
	if errors.Is(err, errType) {
		return MutationResult{}, errType
	}
	if errors.Is(err, redis.TxFailedErr) {
		return MutationResult{}, errors.New("key changed; operation aborted")
	}
	if redis.HasErrorPrefix(err, "EXECABORT") {
		return MutationResult{}, errACL
	}
	var re redis.Error
	if sent && !errors.As(err, &re) {
		return MutationResult{}, errUnknown
	}
	return MutationResult{}, classify(err)
}
