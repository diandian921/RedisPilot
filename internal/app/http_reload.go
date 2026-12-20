// gate:file http-reload
package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/diandian921/RedisPilot/internal/admission"
	"github.com/diandian921/RedisPilot/internal/credentials"
)

type liveClient struct {
	principal
	userID string
	server *mcp.Server
	quota  *admission.Limiter
}

type sharedHTTP struct {
	http.Handler
	mu      sync.Mutex
	raw     []byte
	clients map[string]*liveClient
	quotas  map[string]*admission.Limiter
	closed  bool
}

func retire(clients map[string]*liveClient, keep map[string]*liveClient) {
	for name, cl := range clients {
		if keep[name] != cl {
			for session := range cl.server.Sessions() {
				session.Close()
			}
		}
	}
}

func (h *sharedHTTP) close() {
	h.mu.Lock()
	h.closed = true
	h.quotas = nil
	old := h.clients
	h.clients = nil
	h.raw = nil
	h.mu.Unlock()
	retire(old, nil)
}

// Read and verify the file for every request. Compare bytes, not mtime:
// an atomic rotation can keep both size and timestamp unchanged. Serializing
// reads and publication prevents an older snapshot replacing a newer one.
func (h *sharedHTTP) refresh(p *pilot, d deployment, path string) (map[string]*liveClient, error) {
	return h.refreshFrom(p, d, path, clientData)
}

func (h *sharedHTTP) refreshFrom(p *pilot, d deployment, path string, read func(string) ([]byte, error)) (map[string]*liveClient, error) {
	h.mu.Lock()
	old := h.clients
	defer func() {
		next := h.clients
		h.mu.Unlock()
		retire(old, next)
	}()
	if h.closed {
		return nil, errClients
	}
	// Atomic replacement may race Lstat/Open/SameFile. Reopen once with
	// all checks intact. Never authenticate against cached bytes on error.
	data, err := read(path)
	if err != nil {
		data, err = read(path)
	}
	if err == nil && len(data) > 0 && bytes.Equal(data, h.raw) {
		return h.clients, nil
	}
	next := make(map[string]*liveClient)
	h.raw = nil
	h.clients = nil
	if err != nil {
		return nil, errClients
	}
	parsed, err := parseClients(data)
	if err != nil {
		return nil, errClients
	}
	for _, cl := range parsed {
		prev := old[cl.name]
		if prev != nil && prev.role == cl.role && prev.grantText == cl.grantText && prev.token == cl.token && prev.expires.Equal(cl.expires) {
			next[cl.name] = prev
			continue
		}
		quota := h.quotas[cl.name]
		if quota == nil {
			quota = &admission.Limiter{}
		}
		limits := cl.restrict(d)
		view := p.sharedState.session(cl.name, cl.role, cl.grants, limits)
		view.quota = quota
		s, e := newServer(view, limits)
		if e != nil {
			return nil, e
		}
		next[cl.name] = &liveClient{principal: cl, userID: uuid.NewString(), server: s, quota: quota}
	}
	// Keep only the last validated generation of counters through errors.
	h.quotas = make(map[string]*admission.Limiter, len(next))
	for name, cl := range next {
		h.quotas[name] = cl.quota
	}
	h.clients = next
	h.raw = data
	return next, nil
}

func (h *sharedHTTP) verifier(p *pilot, d deployment, path string) auth.TokenVerifier {
	return func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		clients, err := h.refresh(p, d, path)
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		for _, cl := range clients {
			if subtle.ConstantTimeCompare([]byte(token), []byte(cl.token)) == 1 && credentials.Valid(cl.expires, time.Now()) {
				// Session ownership changes with the authorization generation. The
				// selected view is bound to this request, never looked up by name again.
				return &auth.TokenInfo{UserID: cl.userID, Expiration: cl.expires, Extra: map[string]any{"view": cl.server}}, nil
			}
		}
		return nil, auth.ErrInvalidToken
	}
}
