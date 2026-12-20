package app

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	admission "redispilot/internal/mcp"
	"redispilot/internal/policy"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

type vault interface {
	get(string) (string, error)
	put(string, string) error
	remove(string) error
}
type Identity struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
}
type Update struct {
	Identity
	Description string `json:"description"`
}
type Listing struct {
	Connections []Connection `json:"connections"`
	Approved    []Connection `json:"approved,omitempty"`
}
type poolKey struct {
	name       string
	privileged bool
}
type pool struct {
	revision string
	client   *redis.Client
}

// One service owns the store, credential provider and Redis pools.
// Pagination state belongs to each client identity, never the whole service.
type pilot struct {
	*sharedState
	privileged bool
	pages      pageCache
	scope      policy.Scope
	identity   string
}
type sharedState struct {
	db         *store
	localQuota admission.Limiter
	vault      vault
	mu         sync.Mutex
	pools      map[poolKey]pool
	lookups    map[string]*lookup
	stop       context.CancelFunc
	stopped    chan struct{}
	closed     bool
}

func openPilot(dir string, v vault) (*pilot, error) {
	return openPilotWithInterval(dir, v, 30*time.Second)
}
func openPilotWithInterval(dir string, v vault, interval time.Duration) (*pilot, error) {
	db, err := openStore(dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &pilot{sharedState: &sharedState{db: db, vault: v, pools: make(map[poolKey]pool), lookups: make(map[string]*lookup), stop: cancel, stopped: make(chan struct{})}}
	go p.maintain(ctx, interval)
	return p, nil
}
func (p *pilot) close() {
	p.stop()
	<-p.stopped
	p.mu.Lock()
	p.closed = true
	pools := p.pools
	p.pools = nil
	p.mu.Unlock()
	for _, v := range pools {
		v.client.Close()
	}
	p.db.Close()
}
func (p *pilot) list(ctx context.Context, management bool) (Listing, error) {
	var l Listing
	var err error
	l.Connections, err = p.active(ctx)
	if err == nil && management {
		l.Approved, err = p.db.list(ctx, true)
	}
	return l, err
}

func (p *pilot) password(ctx context.Context, r record) (string, error) {
	switch r.Auth {
	case "none":
		return "", nil
	case "env":
		if value := os.Getenv(r.ref); value != "" {
			return value, nil
		}
	case "keychain":
		return p.readSecret(ctx, r.ref)
	}
	return "", errSecret
}

func classify(err error) error {
	if err == nil || errors.Is(err, redis.Nil) {
		return err
	}
	var ne net.Error
	var cert *tls.CertificateVerificationError
	var handshake tls.RecordHeaderError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return errTimeout
	case redis.HasErrorPrefix(err, "WRONGPASS"), redis.HasErrorPrefix(err, "NOAUTH"):
		return errAuth
	case redis.HasErrorPrefix(err, "NOPERM"):
		return errACL
	case errors.As(err, &cert), errors.As(err, &handshake):
		return errTLS
	case strings.Contains(err.Error(), "DB index is out of range"):
		return errDB
	case errors.Is(err, errBudget):
		return errBudget
	}
	return errRedis
}

// Probe with a disposable client. Never save a failed target or reuse a pool
// to validate a replacement password.
func (p *pilot) probe(ctx context.Context, r record, value string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := r.validate(); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		password := value
		if password == "" {
			var err error
			password, err = p.password(ctx, r)
			if err != nil {
				return err
			}
		}
		c := r.client(password)
		err := classify(c.Ping(ctx).Err())
		c.Close()
		if err != errAuth || attempt > 0 || r.Auth == "none" || value != "" {
			return err
		}
	}
}

// Local CLI only. Approval holds metadata but cannot be used for data access.
func (p *pilot) create(ctx context.Context, r record, value string, approve bool) (Connection, error) {
	if err := r.validate(); err != nil {
		return Connection{}, err
	}
	if (r.Auth == "keychain") != (value != "") || approve && r.Auth == "keychain" {
		return Connection{}, errInvalid
	}
	if !approve {
		if err := p.probe(ctx, r, value); err != nil {
			return Connection{}, err
		}
	}
	if value != "" {
		if err := p.vault.put(r.ref, value); err != nil {
			return Connection{}, err
		}
	}
	if err := p.db.insert(ctx, r, approve); err != nil {
		if value != "" {
			err = errors.Join(err, p.vault.remove(r.ref))
		}
		return Connection{}, err
	}
	return r.Connection, nil
}
func (p *pilot) activate(ctx context.Context, id Identity) (Connection, error) {
	r, err := p.db.get(ctx, id.Name, true)
	if err != nil {
		return Connection{}, err
	}
	if id.Revision != r.Revision {
		return Connection{}, errConflict
	}
	if err = p.probe(ctx, r, ""); err != nil {
		return Connection{}, err
	}
	r.Revision = uuid.NewString()
	return r.Connection, p.db.revise(ctx, r, id.Revision, true)
}
func (p *pilot) update(ctx context.Context, u Update) (Connection, error) {
	r, err := p.db.get(ctx, u.Name, false)
	if err != nil {
		return Connection{}, err
	}
	r.Description = u.Description
	r.Revision = uuid.NewString()
	if err = p.db.revise(ctx, r, u.Revision, false); err != nil {
		return Connection{}, err
	}
	p.evict(u.Name, u.Revision)
	return r.Connection, nil
}

func (p *pilot) rotate(ctx context.Context, id Identity, value string) (Connection, error) {
	r, err := p.db.get(ctx, id.Name, false)
	if err != nil {
		return Connection{}, err
	}
	if r.Revision != id.Revision {
		return Connection{}, errConflict
	}
	if r.Auth == "none" || (r.Auth == "keychain") != (value != "") {
		return Connection{}, errInvalid
	}
	if err = p.probe(ctx, r, value); err != nil {
		return Connection{}, err
	}
	old := r.ref
	r.Revision = uuid.NewString()
	if r.Auth == "keychain" {
		r.ref = uuid.NewString()
		if err = p.vault.put(r.ref, value); err != nil {
			return Connection{}, err
		}
	}
	if err = p.db.revise(ctx, r, id.Revision, false); err != nil {
		if r.Auth == "keychain" {
			err = errors.Join(err, p.vault.remove(r.ref))
		}
		return Connection{}, err
	}
	p.evict(id.Name, id.Revision)
	return r.Connection, p.cleanup(r.Auth, old)
}
func (p *pilot) cleanup(auth, ref string) error {
	if auth == "keychain" && p.vault.remove(ref) != nil {
		return errors.New("connection changed but old keychain entry could not be removed")
	}
	return nil
}
func (p *pilot) remove(ctx context.Context, id Identity) (Connection, error) {
	r, err := p.db.get(ctx, id.Name, false)
	if errors.Is(err, errMissing) {
		r, err = p.db.get(ctx, id.Name, true)
	}
	if err != nil {
		return Connection{}, err
	}
	if err = p.db.drop(ctx, id); err != nil {
		return Connection{}, err
	}
	p.evict(id.Name, id.Revision)
	return r.Connection, p.cleanup(r.Auth, r.ref)
}

func (p *pilot) evict(name, revision string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, old := range p.pools {
		if key.name == name && (revision == "" || revision == old.revision) {
			old.client.Close()
			delete(p.pools, key)
		}
	}
}

type operation func(context.Context, *redis.Client, record) (Page, error)

func (p *pilot) query(ctx context.Context, name, key, action string, op operation) (out Page, err error) {
	defer func() {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errTimeout
		}
	}()
	if !aliasPattern.MatchString(name) {
		return Page{}, errInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := p.db.get(ctx, name, false)
	if err != nil {
		if errors.Is(err, errMissing) {
			p.evict(name, "")
		}
		return Page{}, err
	}
	if !p.scope.Allows(r.ID, action) {
		return Page{}, errMissing
	}
	if !strings.HasPrefix(key, r.Prefix) || len(key) > 512 {
		return Page{}, errScope
	}
	for i := 0; i < 2; i++ {
		c, err := p.client(ctx, r)
		if err != nil {
			return Page{}, err
		}
		result, err := op(ctx, c, r)
		if err != errAuth {
			return result, err
		}
		p.evict(name, r.Revision)
		if r.Auth == "none" {
			break
		}
	}
	return Page{}, errAuth
}
