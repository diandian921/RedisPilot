package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	defaultAccess = "default"
	locked        = "read-only"
)

var (
	errDenied  = errors.New("operation not permitted by deployment, connection or approval")
	errUnknown = errors.New("Redis outcome unknown; inspect the key, do not replay")
	errType    = errors.New("write requires an existing key of the matching type")
	errACL     = errors.New("Redis denied the operation")
)

// The launcher's ceilings use stable connection IDs. Re-adding an alias cannot
// transfer these rights. One-time consent is never returned as a bearer token.
type deployment struct {
	writeID, deleteID                   string
	interactive, manage, noSkill, audit bool
}

func (d deployment) allows(id, action string) bool {
	if id == "" {
		return false
	}
	switch action {
	case "delete":
		return id == d.deleteID
	case "set", "hset":
		return id == d.writeID
	}
	return false
}

func (d deployment) mode(c Connection, action string) string {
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
	Key    string `json:"key"`
	Action string `json:"action" jsonschema:"set or hset"`
	Field  string `json:"field,omitempty"`
	Value  string `json:"value"`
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

func permitted(access, action string) bool {
	if action == "delete" {
		return access == "delete" || access == "write-delete"
	}
	return access == "write" || access == "write-delete"
}
func target(r record) string {
	return fmt.Sprintf("connection=%q id=%q address=%q DB=%d user=%q prefix=%q revision=%q", r.Name, r.ID, r.Address, r.DB, r.Username, r.Prefix, r.Revision)
}
func (p *pilot) changeAccess(ctx context.Context, d deployment, in AccessChange, ask confirm) (Connection, error) {
	r, err := p.db.get(ctx, in.Name, false)
	if err != nil {
		return Connection{}, err
	}
	if in.Revision != r.Revision {
		return Connection{}, errConflict
	}
	if !d.manage || !d.interactive || ask == nil || (r.ID != d.writeID && r.ID != d.deleteID) {
		return Connection{}, errDenied
	}
	switch in.Access {
	case defaultAccess, locked, "write", "delete", "write-delete":
	default:
		return Connection{}, errInvalid
	}
	if permitted(in.Access, "set") && !d.allows(r.ID, "set") || permitted(in.Access, "delete") && !d.allows(r.ID, "delete") {
		return Connection{}, errDenied
	}
	if !ask(ctx, fmt.Sprintf("PERMANENT access change for all sessions: %s from %q to %q", target(r), r.Access, in.Access)) {
		return Connection{}, errDenied
	}
	r.Revision = uuid.NewString()
	r.Access = in.Access
	if err = changed(p.db.ExecContext(ctx, "UPDATE connections SET revision=?,access=? WHERE name=? AND revision=? AND approved=0", r.Revision, r.Access, r.Name, in.Revision)); err != nil {
		return Connection{}, err
	}
	p.evict(r.Name, in.Revision)
	return r.Connection, nil
}

func (p *pilot) mutate(ctx context.Context, d deployment, w Write, ask confirm) (MutationResult, error) {
	if !literal(w.Key) || len(w.Key) > 512 || len(w.Value) > chunk || len(w.Field) > 512 || !utf8.ValidString(w.Value) ||
		!utf8.ValidString(w.Field) || (w.Action == "hset") != (w.Field != "") || w.Action == "delete" && w.Value != "" {
		return MutationResult{}, errInvalid
	}
	r, err := p.db.get(ctx, w.Name, false)
	if err != nil {
		return MutationResult{}, err
	}
	if r.Revision != w.Revision {
		return MutationResult{}, errConflict
	}
	if !strings.HasPrefix(w.Key, r.Prefix) {
		return MutationResult{}, errScope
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
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return MutationResult{}, err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return MutationResult{}, err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	if err = checkCurrent(ctx, conn, r, w.Key); err != nil {
		return MutationResult{}, err
	}
	return applyMutation(ctx, c, w)
}

func checkCurrent(ctx context.Context, c *sql.Conn, r record, key string) error {
	// An explicit read-only prefix on the same database also covers aliases.
	var current, blocked int
	err := c.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM connections WHERE connection_id=? AND revision=? AND approved=0),
 EXISTS(SELECT 1 FROM connections WHERE approved=0 AND address=? AND db=? AND access='read-only' AND instr(?,prefix)=1)`, r.ID, r.Revision, r.Address, r.DB, key).Scan(&current, &blocked)
	if err != nil {
		return err
	}
	if current != 1 {
		return errConflict
	}
	if blocked != 0 {
		return errDenied
	}
	return nil
}

func applyMutation(ctx context.Context, c *redis.Client, w Write) (MutationResult, error) {
	var sent, applied bool
	var err error
	if w.Action == "delete" {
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
			if !(w.Action == "set" && kind == "string" || w.Action == "hset" && kind == "hash") {
				return errType
			}
			var set *redis.BoolCmd
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				sent = true
				if w.Action == "set" {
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
