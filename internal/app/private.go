package app

import (
	"context"
	"errors"
	"net/netip"
	"strings"

	"github.com/diandian921/RedisPilot/internal/registry"
)

// This storage-only discriminator is deliberately unknown to older readers.
// It cannot be supplied as a CLI auth method or inherited via import.
const privateKeychain registry.AuthMethod = "keychain-private"

func (r record) storedAuth() registry.AuthMethod {
	if r.PrivatePlaintext {
		return privateKeychain
	}
	return r.Auth
}

// gate:function private-endpoint
func (r record) validatePrivate() error {
	a, err := netip.ParseAddrPort(r.Address)
	if err != nil || !a.Addr().Is4() || !a.Addr().IsPrivate() || a.Port() == 0 || a.String() != r.Address ||
		r.TLS || r.Auth != registry.Keychain || r.Access != locked {
		return errors.New("private plaintext requires a fixed RFC 1918 IPv4:port, no TLS, keychain authentication and read-only access")
	}
	return nil
}

func (o commandOptions) migrate(ctx context.Context, p *pilot, id Identity) error {
	old, err := p.db.get(ctx, id.Name, false)
	if err != nil {
		return err
	}
	next, err := o.migrationTarget(old)
	if err != nil {
		return err
	}
	if !o.apply {
		return emit(struct {
			Preview    bool       `json:"preview"`
			PreviousID string     `json:"previous_id"`
			Target     Connection `json:"target"`
			Warning    string     `json:"warning"`
		}{true, old.ID, next, "Password and data travel without TLS. Applying replaces the ID and requires new grants."}, nil)
	}
	value, err := inputSecret()
	if err != nil {
		return err
	}
	r := newRecord(next, "")
	if err = p.probe(ctx, r, value); err != nil {
		return err
	}
	return emit(p.replaceSocket(ctx, old, r, value))
}

// Preserve the scope from the current revision, never from CLI arguments.
// Do not allocate or advertise a usable ID or revision on preview.
func (o commandOptions) migrationTarget(old record) (Connection, error) {
	if o.connection.Revision != old.Revision {
		return Connection{}, errConflict
	}
	if !o.connection.PrivatePlaintext || !strings.HasPrefix(old.Address, "/") || old.Auth != registry.NoAuth || old.Access != locked {
		return Connection{}, errDenied
	}
	c := old.Connection
	c.ID, c.Revision = "", ""
	c.Address, c.Username = o.connection.Address, o.connection.Username
	c.Auth, c.PrivatePlaintext = registry.Keychain, true
	return c, newRecord(c, "").validate()
}

func (p *pilot) replaceSocket(ctx context.Context, old, r record, value string) (Connection, error) {
	c, err := p.persistCredential(r, value, func() error {
		return changed(p.db.ExecContext(ctx, `UPDATE connections SET address=?, username=?, auth=?, ref=?, revision=?, connection_id=?
 WHERE name=? AND revision=? AND connection_id=? AND approved=0 AND access=? AND auth=? AND address=?`,
			r.Address, r.Username, r.storedAuth(), r.ref, r.Revision, r.ID, old.Name, old.Revision, old.ID, locked, registry.NoAuth, old.Address))
	})
	if err == nil {
		p.evict(old.Name, old.Revision)
	}
	return c, err
}
