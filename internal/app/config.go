// gate:file config
package app

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"

	"github.com/diandian921/RedisPilot/internal/registry"
	"github.com/diandian921/RedisPilot/internal/wire"
)

var (
	aliasPattern = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_-]{0,47}$")
	envPattern   = regexp.MustCompile("^REDISPILOT_SECRET_[a-zA-Z0-9_]+$")
	errInvalid   = errors.New("invalid connection or credential source")
	errPrefix    = errors.New("key or prefix outside connection scope")
	errCapacity  = errors.New("connection limit reached (32 including pending approvals)")
	errConflict  = errors.New("connection already exists or revision changed; list again")
	errMissing   = errors.New("unknown connection")
	errSecret    = errors.New("credential unavailable")
	errTimeout   = errors.New("operation timed out")
	errAuth      = errors.New("authentication failed")
	errRedis     = errors.New("request to Redis failed")
	errBudget    = wire.ErrBudget
)

type Connection = registry.Connection

type record struct {
	Connection
	ref string
}

func literal(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsAny(s, "*?[]\\\x00\r\n")
}
func (s record) validate() error {
	if !aliasPattern.MatchString(s.Name) || len(s.Description) > 160 || s.DB < 0 || s.DB > 65535 ||
		len(s.Prefix) == 0 || len(s.Prefix) > 128 || !literal(s.Prefix) || len(s.Username) > 128 ||
		len(s.Address) > 255 || strings.ContainsAny(s.Address, "\x00\r\n") {
		return errInvalid
	}
	switch s.Auth {
	case registry.NoAuth:
		if s.Username != "" || s.ref != "" {
			return errInvalid
		}
	case registry.Environment:
		if !envPattern.MatchString(s.ref) {
			return errInvalid
		}
	case registry.Keychain:
		if s.ref == "" {
			return errInvalid
		}
	default:
		return errInvalid
	}
	if s.PrivatePlaintext {
		return s.validatePrivate()
	}
	if strings.HasPrefix(s.Address, "/") {
		if s.TLS {
			return errInvalid
		}
		return nil
	}
	host, port, err := net.SplitHostPort(s.Address)
	p, pe := strconv.Atoi(port)
	if err != nil || pe != nil || p < 1 || p > 65535 || host == "" || strings.ContainsAny(host, "/@ \t") {
		return errInvalid
	}
	if s.Auth != registry.NoAuth && !s.TLS && !net.ParseIP(host).IsLoopback() {
		return errors.New("remote authentication requires TLS")
	}
	return nil
}

// Fixed RESP2 targets never negotiate maintenance redirects. Explicitly
// setting both options prevents synchronous DNS detection for socket paths
// before the library starts honoring the request context.
func fixedEndpoint() *maintnotifications.Config {
	return &maintnotifications.Config{Mode: maintnotifications.ModeDisabled, EndpointType: maintnotifications.EndpointTypeNone}
}

func (s record) client(password string) *redis.Client {
	o := &redis.Options{Network: "tcp", Addr: s.Address, DB: s.DB, Username: s.Username, Password: password, Protocol: 2, DisableIdentity: true,
		MaintNotificationsConfig: fixedEndpoint(), MaxRetries: -1, DialerRetries: 1, ContextTimeoutEnabled: true, PoolSize: 4, MaxActiveConns: 4,
		DialTimeout: 2 * time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 2 * time.Second, PoolTimeout: 2 * time.Second, ConnMaxIdleTime: time.Minute}
	if strings.HasPrefix(s.Address, "/") {
		o.Network = "unix"
	}
	if s.TLS {
		host, _, _ := net.SplitHostPort(s.Address)
		o.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	}
	dial := redis.NewDialer(o)
	o.Dialer = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return wire.Bounded(c), nil
	}
	return redis.NewClient(o)
}
