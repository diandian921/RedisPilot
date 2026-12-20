package app

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"redispilot/internal/credentials"
	"redispilot/internal/policy"
	"redispilot/internal/transport"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type httpConfig struct {
	listen, clients, cert, key, host string
}

func (c *httpConfig) flags(f *flag.FlagSet) {
	f.StringVar(&c.listen, "listen", "127.0.0.1:8765", "explicit IP:port; TLS required off loopback")
	f.StringVar(&c.clients, "clients", "", "private client identity file (required)")
	f.StringVar(&c.cert, "tls-cert", "", "PEM certificate chain")
	f.StringVar(&c.key, "tls-key", "", "PEM private key")
	f.StringVar(&c.host, "host", "", "additional exact DNS hostname for TLS clients")
}

var (
	errClients = errors.New("expected a private 0600 clients file with unique names, roles and 64-hex tokens")
	dnsName    = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)
)

type principal struct {
	name, role, token string
	expires           time.Time
	scope             string
}

func loadClients(path string) ([]principal, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !ownerOnly(path, info) || info.Size() > 16384 {
		return nil, errClients
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errClients
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(info, st) || !ownerOnly(path, st) || st.Size() > 16384 {
		return nil, errClients
	}
	var clients []principal
	scan := bufio.NewScanner(io.LimitReader(f, 16385))
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) == 0 {
			continue
		}
		if (len(fields) < 3 || len(fields) > 5) || len(clients) >= 32 || !aliasPattern.MatchString(fields[0]) {
			return nil, errClients
		}
		client := principal{name: fields[0], role: fields[1], token: fields[2]}
		if len(fields) >= 4 {
			client.expires, err = credentials.Expiry(fields[3])
			if err != nil {
				return nil, errClients
			}
		}
		if len(fields) == 5 {
			client.scope = fields[4]
			if _, ok := policy.Parse(client.scope); !ok || client.role != "reader" {
				return nil, errClients
			}
		}
		switch client.role {
		case "reader", "manager", "operator", "admin":
		default:
			return nil, errClients
		}
		if len(client.token) != 64 || strings.ToLower(client.token) != client.token {
			return nil, errClients
		}
		if _, err = hex.DecodeString(client.token); err != nil {
			return nil, errClients
		}
		for _, prev := range clients {
			if prev.name == client.name || prev.token == client.token {
				return nil, errClients
			}
		}
		clients = append(clients, client)
	}
	if scan.Err() != nil || len(clients) == 0 {
		return nil, errClients
	}
	return clients, nil
}

func (c principal) restrict(d deployment) deployment {
	d.manage = d.manage && (c.role == "manager" || c.role == "admin")
	if c.role != "operator" && c.role != "admin" {
		d.writeID, d.deleteID, d.interactive = "", "", false
	}
	return d
}
func (c httpConfig) validate() error {
	addr, err := netip.ParseAddrPort(c.listen)
	if err != nil || addr.Addr().Unmap().IsUnspecified() || addr.Addr().Unmap().IsMulticast() || addr.Addr().Zone() != "" {
		return errors.New("listen must be a specific IP:port")
	}
	if (c.cert == "") != (c.key == "") || c.cert == "" && (!addr.Addr().IsLoopback() || c.host != "") {
		return errors.New("provide both TLS certificate and key for non-loopback listeners or DNS aliases")
	}
	if c.host != "" && (!dnsName.MatchString(c.host) || strings.Contains(c.host, "..")) {
		return errors.New("expected an exact DNS hostname without port")
	}
	return nil
}

type statelessHTTP struct{}

type sharedHTTP struct {
	http.Handler
	servers map[string]*mcp.Server
}

func (h *sharedHTTP) close() {
	for _, s := range h.servers {
		for session := range s.Sessions() {
			session.Close()
		}
	}
}
func newSharedHTTP(p *pilot, d deployment, c httpConfig, bound string) (*sharedHTTP, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	clients, err := loadClients(c.clients)
	if err != nil {
		return nil, err
	}
	h := &sharedHTTP{servers: make(map[string]*mcp.Server)}
	for _, cl := range clients {
		limits := cl.restrict(d)
		view := &pilot{sharedState: p.sharedState, privileged: limits.writeID != "" || limits.deleteID != ""}
		view.scope, _ = policy.Parse(cl.scope)
		view.identity = cl.name
		s, err := newServer(view, limits)
		if err != nil {
			return nil, err
		}
		h.servers[cl.name] = s
	}
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		var name string
		var expiry time.Time
		// Recheck even on an established session. New roles or grants require restart.
		current, err := loadClients(c.clients)
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		for _, cl := range current {
			if subtle.ConstantTimeCompare([]byte(token), []byte(cl.token)) == 1 {
				for _, initial := range clients {
					if initial.name == cl.name && initial.role == cl.role && initial.scope == cl.scope && initial.expires.IsZero() == cl.expires.IsZero() && credentials.Valid(cl.expires, time.Now()) {
						name, expiry = cl.name, cl.expires
					}
				}
			}
		}
		if name == "" {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: name, Expiration: expiry}, nil
	}
	// The SDK binds each stateful MCP session to the authenticated user ID.
	// Distinct servers keep tool exposure and outstanding confirmations separate.
	lookup := func(r *http.Request) *mcp.Server {
		return h.servers[auth.TokenInfoFromContext(r.Context()).UserID]
	}
	modern := mcp.NewStreamableHTTPHandler(lookup, &mcp.StreamableHTTPOptions{Stateless: true, MaxRequestBodyBytes: 128 << 10, DisableLocalhostProtection: c.host != ""})
	stream := mcp.NewStreamableHTTPHandler(lookup, &mcp.StreamableHTTPOptions{SessionTimeout: 10 * time.Minute, MaxRequestBodyBytes: 128 << 10,
		// An explicit TLS alias (e.g. the container gateway) is validated below.
		DisableLocalhostProtection: c.host != ""})
	protected := auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Forward the verified identity, never the bearer credential, to MCP tools.
		r.Header.Del("Authorization")
		if r.Header.Get("Mcp-Protocol-Version") == "2026-07-28" {
			modern.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), statelessHTTP{}, true)))
			return
		}
		stream.ServeHTTP(w, r)
	}))
	h.Handler, err = transport.Guard(bound, c.host, c.cert != "", protected)
	if err != nil {
		return nil, err
	}
	return h, nil
}

func serveHTTP(ctx context.Context, p *pilot, d deployment, c httpConfig) error {
	if err := c.validate(); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", c.listen)
	if err != nil {
		return err
	}
	defer listener.Close()
	bound := listener.Addr().String()
	h, err := newSharedHTTP(p, d, c, bound)
	if err != nil {
		return err
	}
	defer h.close()
	server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16 << 10}
	scheme := "http"
	if c.cert != "" {
		pair, err := tls.LoadX509KeyPair(c.cert, c.key)
		if err != nil {
			return errors.New("cannot load server TLS certificate and key")
		}
		listener = tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
		scheme = "https"
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	fmt.Fprintf(os.Stderr, "RedisPilot listening on %s://%s/mcp\n", scheme, bound)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// End long-lived SSE streams before draining remaining HTTP requests.
		h.close()
		if err := server.Shutdown(shutdown); err != nil {
			return server.Close()
		}
		return nil
	}
}
