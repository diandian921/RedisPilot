// gate:file authorization
package app

import (
	"context"
	"errors"
	"github.com/diandian921/RedisPilot/internal/admission"
	"strings"

	"github.com/diandian921/RedisPilot/internal/policy"
)

// Shared credentials and pools have a service lifetime. Cursors, caller
// identity and the permission ceiling always belong to one fresh session.
func (state *sharedState) session(identity string, role policy.Role, grants policy.Scope, d deployment) *pilot {
	return &pilot{sharedState: state, identity: identity, role: role, grants: grants, privileged: grants == nil && (role == "" || role.CanWrite()) && (d.writeID != "" || d.deleteID != "")}
}

func (p *pilot) canManage() bool {
	return p.grants == nil && (p.role == "" || p.role.CanManage())
}

// Resolve the stable ID before any cache, credential, approval or Redis I/O.
// Mutations share admission with reads but never enter their retry loop.
func (p *pilot) authorize(ctx context.Context, name, key string, action policy.Action) (record, error) {
	if !aliasPattern.MatchString(name) {
		return record{}, errInvalid
	}
	switch action {
	case policy.Set, policy.HSet, policy.Delete:
		if p.grants != nil || p.role != "" && !p.role.CanWrite() {
			return record{}, errDenied
		}
	case policy.Inspect, policy.Read, policy.Scan:
	default:
		return record{}, errDenied
	}
	r, err := p.db.get(ctx, name, false)
	if err != nil {
		if errors.Is(err, errMissing) {
			p.evict(name, "")
		}
		return record{}, err
	}
	if p.grants != nil && !p.grants.Allows(r.ID, action) {
		return record{}, errMissing
	}
	if !strings.HasPrefix(key, r.Prefix) || len(key) > 512 {
		return record{}, errPrefix
	}
	admission.Target(ctx, r.Name)
	return r, nil
}
