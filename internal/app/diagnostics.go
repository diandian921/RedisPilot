package app

import (
	"context"
	"errors"
	"time"

	"github.com/diandian921/RedisPilot/internal/admission"
	"github.com/diandian921/RedisPilot/internal/registry"
	"github.com/diandian921/RedisPilot/internal/wire"
)

var errTLS = errors.New("failed TLS handshake with Redis")
var errDB = errors.New("failed database selection in Redis")

var errDNS = errors.New("could not resolve Redis address")
var errDial = errors.New("could not connect to Redis")
var errDisconnect = errors.New("connection to Redis interrupted")
var errResponse = errors.New("error returned by Redis endpoint")

// Expose only stable categories and reviewed messages. Never stringify an
// arbitrary upstream error: it can contain endpoints, keys or credentials.
func healthStatus(err error) (string, string) {
	if err == nil {
		return "ok", "ok"
	}
	for _, entry := range []struct {
		cause error
		code  string
	}{
		{errTimeout, "timeout"}, {context.DeadlineExceeded, "timeout"}, {context.Canceled, "canceled"},
		{errSecret, "credential"}, {errAuth, "authentication"}, {errACL, "denied"},
		{errTLS, "tls"}, {errDB, "database"}, {errBudget, "budget"},
		{wire.ErrProtocol, "protocol"}, {errDNS, "dns"}, {errDial, "connect"},
		{errDisconnect, "disconnected"}, {errResponse, "server"},
	} {
		if errors.Is(err, entry.cause) {
			return entry.cause.Error(), entry.code
		}
	}
	return errRedis.Error(), "error"
}

func recordOutcome(ctx context.Context, err error) {
	switch {
	case errors.Is(err, errTimeout), errors.Is(err, context.DeadlineExceeded):
		admission.Outcome(ctx, "timeout")
	case errors.Is(err, errDenied), errors.Is(err, errPrefix), errors.Is(err, errACL):
		admission.Outcome(ctx, "denied")
	case errors.Is(err, errDNS), errors.Is(err, errDial), errors.Is(err, errDisconnect), errors.Is(err, wire.ErrProtocol), errors.Is(err, errResponse), errors.Is(err, errBudget):
		_, code := healthStatus(err)
		admission.Outcome(ctx, code)
	case errors.Is(err, errUnknown):
		admission.Outcome(ctx, "unknown")
	}
}

func (readOptions) toolSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"name", "key"},
		"properties": map[string]any{"name": map[string]string{"type": "string"}, "key": map[string]string{"type": "string"},
			"redact":       map[string]string{"type": "boolean"},
			"field_pages":  map[string]any{"type": "boolean", "description": "Page a selected Hash field up to 128 KiB. Requires field and HMGET."},
			"fields_only":  map[string]any{"type": "boolean", "description": "List Hash field names without values. Omit field."},
			"stream_count": map[string]any{"type": "integer", "minimum": 1, "maximum": pageItems, "description": "Return up to this many Stream records in records. Omit for single-entry format."},
			"cursor":       map[string]string{"type": "string"},
			"field":        map[string]any{"type": "string", "minLength": 1, "maxLength": 512, "description": "Select one nonempty Hash field. Omit for paged reads."}}}
}

type probeResult struct {
	PrivatePlaintext bool                `json:"private_plaintext,omitempty"`
	Name             string              `json:"name"`
	DB               int                 `json:"db"`
	TLS              bool                `json:"tls"`
	Auth             registry.AuthMethod `json:"auth"`
	Code             string              `json:"code"`
	State            string              `json:"state"`
	Elapsed          int64               `json:"elapsed_ms"`
}

func targetHealth(ctx context.Context, dir, name string) error {
	p, err := openPilot(dir, systemVault{})
	if err != nil {
		return err
	}
	defer p.close()
	rows, err := p.active(ctx)
	if err != nil {
		return err
	}
	results := []probeResult{}
	var failed error
	for _, row := range rows {
		if name != "" && row.Name != name {
			continue
		}
		r, e := p.db.get(ctx, row.Name, false)
		if e != nil {
			return e
		}
		if r.Revision != row.Revision {
			return errConflict
		}
		start := time.Now()
		e = p.probe(ctx, r, "")
		status, code := healthStatus(e)
		if e != nil {
			failed = errors.New("one or more Redis probes failed")
		}
		results = append(results, probeResult{row.PrivatePlaintext, row.Name, row.DB, row.TLS, row.Auth, code, status, time.Since(start).Milliseconds()})
	}
	if name != "" && len(results) == 0 {
		return errMissing
	}
	if err = emit(results, nil); err != nil {
		return err
	}
	return failed
}

// Only inspect the explicitly selected file. Never print tokens or scopes.
func grantHealth(file string, now time.Time) error {
	clients, err := loadClients(file)
	if err != nil {
		return err
	}
	type grant struct {
		Client  string `json:"client"`
		State   string `json:"state"`
		Expires string `json:"expires,omitempty"`
	}
	results := []grant{}
	var expired error
	for _, cl := range clients {
		item := grant{Client: cl.name, State: "no_expiry"}
		if !cl.expires.IsZero() {
			item.Expires = cl.expires.UTC().Format(time.RFC3339)
			item.State = "valid"
			if !now.Before(cl.expires) {
				item.State = "expired"
				expired = errors.New("expired client grant")
			} else if cl.expires.Sub(now) <= 7*24*time.Hour {
				item.State = "expires_soon"
			}
		}
		results = append(results, item)
	}
	if err = emit(results, nil); err != nil {
		return err
	}
	return expired
}
