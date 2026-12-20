package app

import (
	"context"
	"errors"
	admission "redispilot/internal/mcp"
	"time"
)

var errTLS = errors.New("Redis TLS handshake failed")
var errDB = errors.New("Redis database selection failed")

func recordOutcome(ctx context.Context, err error) {
	switch {
	case errors.Is(err, errTimeout), errors.Is(err, context.DeadlineExceeded):
		admission.Outcome(ctx, "timeout")
	case errors.Is(err, errDenied), errors.Is(err, errScope), errors.Is(err, errACL):
		admission.Outcome(ctx, "denied")
	case errors.Is(err, errUnknown):
		admission.Outcome(ctx, "unknown")
	}
}

func readSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"name", "key"},
		"properties": map[string]any{"name": map[string]string{"type": "string"}, "key": map[string]string{"type": "string"},
			"redact": map[string]string{"type": "boolean"},
			"cursor": map[string]string{"type": "string"},
			"field":  map[string]any{"type": "string", "minLength": 1, "maxLength": 512, "description": "Select one nonempty Hash field. Omit for paged reads."}}}
}

type probeResult struct {
	Name    string `json:"name"`
	DB      int    `json:"db"`
	TLS     bool   `json:"tls"`
	Auth    string `json:"auth"`
	State   string `json:"state"`
	Elapsed int64  `json:"elapsed_ms"`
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
		status := "ok"
		if e = p.probe(ctx, r, ""); e != nil {
			status = e.Error()
			failed = errors.New("one or more Redis probes failed")
		}
		results = append(results, probeResult{row.Name, row.DB, row.TLS, row.Auth, status, time.Since(start).Milliseconds()})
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
