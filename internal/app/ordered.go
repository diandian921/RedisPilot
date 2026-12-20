// gate:file ordered-compare
package app

import (
	"context"
	"sync"
)

// Results are indexed by request order. Join every worker before returning
// to prevent late Redis calls, output races and partial comparisons.
func compareOrdered(ctx context.Context, targets []KeyInput, read func(context.Context, KeyInput) (Page, error)) (Page, error) {
	const parallelism = 4
	results := make([]Page, len(targets))
	failures := make([]error, len(targets))
	var group sync.WaitGroup
	jobs := make(chan int, len(targets))
	for i := range targets {
		jobs <- i
	}
	close(jobs)
	for range min(len(targets), parallelism) {
		group.Go(func() {
			for i := range jobs {
				if ctx.Err() != nil {
					failures[i] = errTimeout
					continue
				}
				results[i], failures[i] = read(ctx, targets[i])
			}
		})
	}
	group.Wait()
	for _, err := range failures {
		if err != nil {
			return Page{}, err
		}
	}
	out := results[0]
	for _, m := range results[1:] {
		out.Findings = append(out.Findings, m.Findings...)
		out.Also = append(out.Also, Metadata{Type: m.Type, TTL: m.TTL, Length: m.Length})
	}
	return out, nil
}
