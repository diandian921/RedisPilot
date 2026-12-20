// gate:file pools
package app

import (
	"context"
	"maps"
	"time"

	"github.com/redis/go-redis/v9"
)

// Native keychain calls have no cancellation API. Coalesce reads of the same
// reference, bound outstanding native calls, and let each waiter time out.
// Results live only as long as the current waiters; rotations use fresh refs.
type lookup struct {
	done  chan struct{}
	value string
	err   error
}

// gate:function read-secret
func (p *sharedState) readSecret(ctx context.Context, ref string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	p.mu.Lock()
	call := p.lookups[ref]
	if call == nil {
		if len(p.lookups) >= 32 || p.closed {
			p.mu.Unlock()
			return "", errSecret
		}
		call = &lookup{done: make(chan struct{})}
		p.lookups[ref] = call
		go func() {
			call.value, call.err = p.vault.get(ref)
			p.mu.Lock()
			delete(p.lookups, ref)
			close(call.done)
			p.mu.Unlock()
		}()
	}
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-call.done:
		return call.value, call.err
	}
}

// Reconcile on listings, cold opens and during idle periods. Snapshot the
// actual pools before reading SQLite so a delayed sweep cannot close a newer
// pool installed under the same name while the query was in flight.
func (p *sharedState) active(ctx context.Context) ([]Connection, error) {
	p.mu.Lock()
	snapshot := maps.Clone(p.pools)
	p.mu.Unlock()
	rows, err := p.db.list(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(snapshot) == 0 {
		return rows, nil
	}
	live := make(map[string]string, len(rows))
	for _, r := range rows {
		live[r.Name] = r.Revision
	}
	var retired []*redis.Client
	p.mu.Lock()
	for key, entry := range snapshot {
		if entry.revision != live[key.name] && p.pools[key] == entry {
			delete(p.pools, key)
			retired = append(retired, entry.client)
		}
	}
	p.mu.Unlock()
	for _, c := range retired {
		c.Close()
	}
	return rows, nil
}

func (p *sharedState) maintain(ctx context.Context, interval time.Duration) {
	defer close(p.stopped)
	timer := time.NewTicker(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			p.mu.Lock()
			hasPools := len(p.pools) > 0
			p.mu.Unlock()
			if hasPools {
				_, _ = p.active(ctx)
			}
		}
	}
}

// gate:function client
func (p *pilot) client(ctx context.Context, r record) (*redis.Client, error) {
	key := poolKey{r.Name, p.privileged}
	p.mu.Lock()
	cached, ok := p.pools[key]
	p.mu.Unlock()
	if ok && cached.revision == r.Revision {
		return cached.client, nil
	}

	// A slow vault must not hold the shared cache lock. Revalidate the record
	// after waiting, before opening any network connection.
	value, err := p.password(ctx, r)
	if err != nil {
		return nil, err
	}
	rows, err := p.active(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Name != r.Name {
			continue
		}
		if row.ID != r.ID || row.Revision != r.Revision {
			return nil, errConflict
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		c := r.client(value)
		p.mu.Lock()
		old, exists := p.pools[key]
		closed := p.closed
		if !exists && !closed {
			p.pools[key] = pool{r.Revision, c}
		}
		p.mu.Unlock()
		if closed || exists {
			c.Close()
			if closed || old.revision != r.Revision {
				return nil, errConflict
			}
			return old.client, nil
		}
		return c, nil
	}
	return nil, errMissing
}
