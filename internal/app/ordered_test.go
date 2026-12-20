package app

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// gate:test ordered-workers
func TestOrderedWorkers(t *testing.T) {
	targets := make([]KeyInput, 16)
	for i := range targets {
		targets[i] = KeyInput{Name: "lab", Key: strconv.Itoa(i)}
	}
	var active, peak atomic.Int32
	ready := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var reached atomic.Bool
	results, e := compareOrdered(ctx, targets, func(ctx context.Context, k KeyInput) (Page, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		if n == 4 && reached.CompareAndSwap(false, true) {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return Page{}, ctx.Err()
		}
		return Page{Type: k.Key}, nil
	})
	if e != nil || active.Load() != 0 || peak.Load() != 4 || results.Type != "0" || len(results.Also) != 15 {
		t.Fatal(e, active.Load(), peak.Load())
	}
	for i, x := range results.Also {
		if x.Type != targets[i+1].Key {
			t.Fatal("reordered")
		}
	}
	out, e := compareOrdered(ctx, targets, func(ctx context.Context, k KeyInput) (Page, error) {
		switch k.Key {
		case "2":
			return Page{}, errMissing
		case "7":
			return Page{}, errDenied
		}
		return Page{Type: "string"}, nil
	})
	if e != errMissing || out.Type != "" || len(out.Also) > 0 {
		t.Fatal("partial results or unstable error")
	}
	cancel()
	if _, e = compareOrdered(ctx, targets, func(context.Context, KeyInput) (Page, error) { panic("late start") }); e != errTimeout {
		t.Fatal(e)
	}
}

func BenchmarkCompareWorkers(b *testing.B) {
	targets := make([]KeyInput, 16)
	read := func(context.Context, KeyInput) (Page, error) {
		time.Sleep(2 * time.Millisecond)
		return Page{Type: "string"}, nil
	}
	b.Run("serial", func(b *testing.B) {
		for b.Loop() {
			for _, key := range targets {
				_, _ = read(b.Context(), key)
			}
		}
	})
	b.Run("bounded", func(b *testing.B) {
		for b.Loop() {
			_, _ = compareOrdered(b.Context(), targets, read)
		}
	})
}
