// gate:file core
package app

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/diandian921/RedisPilot/internal/admission"
	"github.com/diandian921/RedisPilot/internal/policy"
	"github.com/diandian921/RedisPilot/internal/registry"
	"github.com/diandian921/RedisPilot/internal/wire"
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
	quota      *admission.Limiter
	privileged bool
	pages      pageCache
	grants     policy.Scope
	identity   string
	role       policy.Role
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
	state := &sharedState{db: db, vault: v, pools: make(map[poolKey]pool), lookups: make(map[string]*lookup), stop: cancel, stopped: make(chan struct{})}
	p := state.session("", "", nil, deployment{})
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

func (p *sharedState) password(ctx context.Context, r record) (string, error) {
	switch r.Auth {
	case registry.NoAuth:
		return "", nil
	case registry.Environment:
		if value := os.Getenv(r.ref); value != "" {
			return value, nil
		}
	case registry.Keychain:
		return p.readSecret(ctx, r.ref)
	}
	return "", errSecret
}

func classify(err error) error {
	if err == nil || errors.Is(err, redis.Nil) {
		return err
	}
	var ne net.Error
	var dns *net.DNSError
	var op *net.OpError
	var response redis.Error
	var cert *tls.CertificateVerificationError
	var handshake tls.RecordHeaderError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return errTimeout
	case errors.Is(err, context.Canceled):
		return context.Canceled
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
	case errors.Is(err, wire.ErrProtocol):
		return wire.ErrProtocol
	case errors.As(err, &dns):
		return errDNS
	case errors.As(err, &op) && op.Op == "dial":
		return errDial
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, net.ErrClosed), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE), errors.As(err, &ne):
		return errDisconnect
	case errors.As(err, &response):
		return errResponse
	}
	return errRedis
}

// Probe with a disposable client. Never save a failed target or reuse a pool
// to validate a replacement password.
func (p *sharedState) probe(ctx context.Context, r record, value string) error {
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
		if err != errAuth || attempt > 0 || r.Auth == registry.NoAuth || value != "" {
			return err
		}
	}
}

// Local CLI only. Approval holds metadata but cannot be used for data access.
// gate:function create
func (p *pilot) create(ctx context.Context, r record, value string, approve bool) (Connection, error) {
	if !p.canManage() {
		return Connection{}, errDenied
	}
	if err := r.validate(); err != nil {
		return Connection{}, err
	}
	if (r.Auth == registry.Keychain) != (value != "") || approve && r.Auth == registry.Keychain {
		return Connection{}, errInvalid
	}
	if !approve {
		if err := p.probe(ctx, r, value); err != nil {
			return Connection{}, err
		}
	}
	return p.persistCredential(r, value, func() error { return p.db.insert(ctx, r, approve) })
}

// Keep the current record live until the new secret is available. A failed
// compare-and-swap must only remove the staged, uniquely named credential.
func (p *pilot) persistCredential(r record, value string, commit func() error) (Connection, error) {
	if value != "" {
		if err := p.vault.put(r.ref, value); err != nil {
			return Connection{}, err
		}
	}
	if err := commit(); err != nil {
		if value != "" {
			err = errors.Join(err, p.vault.remove(r.ref))
		}
		return Connection{}, err
	}
	return r.Connection, nil
}

// gate:function activate
func (p *pilot) activate(ctx context.Context, id Identity) (Connection, error) {
	if !p.canManage() {
		return Connection{}, errDenied
	}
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
	if !p.canManage() {
		return Connection{}, errDenied
	}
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

// gate:function rotate
func (p *pilot) rotate(ctx context.Context, id Identity, value string) (Connection, error) {
	if !p.canManage() {
		return Connection{}, errDenied
	}
	r, err := p.db.get(ctx, id.Name, false)
	if err != nil {
		return Connection{}, err
	}
	if r.Revision != id.Revision {
		return Connection{}, errConflict
	}
	if r.Auth == registry.NoAuth || (r.Auth == registry.Keychain) != (value != "") {
		return Connection{}, errInvalid
	}
	if err = p.probe(ctx, r, value); err != nil {
		return Connection{}, err
	}
	old := r.ref
	r.Revision = uuid.NewString()
	if r.Auth == registry.Keychain {
		r.ref = uuid.NewString()
	}
	if _, err = p.persistCredential(r, value, func() error { return p.db.revise(ctx, r, id.Revision, false) }); err != nil {
		return Connection{}, err
	}
	p.evict(id.Name, id.Revision)
	return r.Connection, p.cleanup(r.Auth, old)
}

// gate:function cleanup
func (p *sharedState) cleanup(auth registry.AuthMethod, ref string) error {
	if auth == registry.Keychain && p.vault.remove(ref) != nil {
		return errors.New("connection changed but old keychain entry could not be removed")
	}
	return nil
}

// gate:function remove
func (p *pilot) remove(ctx context.Context, id Identity) (Connection, error) {
	if !p.canManage() {
		return Connection{}, errDenied
	}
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

func (p *sharedState) evict(name, revision string) {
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

func (p *pilot) query(ctx context.Context, name, key string, action policy.Action, op operation) (out Page, err error) {
	defer func() {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errTimeout
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, err := p.authorize(ctx, name, key, action)
	if err != nil {
		return Page{}, err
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
		if r.Auth == registry.NoAuth {
			break
		}
	}
	return Page{}, errAuth
}
