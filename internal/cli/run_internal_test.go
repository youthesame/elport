package cli

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestOrderedParallelAvoidsHeadOfLineBlockingWithBoundedLookahead(t *testing.T) {
	const n = 24
	window := int32(2 * batchReadWorkers)
	release := make(chan struct{})
	var started, finished atomic.Int32
	done := make(chan []int, 1)
	go func() {
		var order []int
		orderedParallel(n, batchReadWorkers, func(i int) int {
			started.Add(1)
			if i == 0 {
				<-release
			}
			finished.Add(1)
			return i
		}, func(i, v int) {
			if i != v {
				t.Errorf("emit(%d) got result of item %d", i, v)
			}
			order = append(order, v)
		})
		done <- order
	}()

	fail := func(format string, args ...any) {
		close(release)
		<-done
		t.Fatalf(format, args...)
	}
	deadline := time.Now().Add(5 * time.Second)
	for finished.Load() < window-1 {
		if time.Now().After(deadline) {
			fail("a blocked first item starved later items: started=%d finished=%d", started.Load(), finished.Load())
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got := started.Load(); got != window {
		fail("lookahead must stop at the window bound: started=%d, want %d", got, window)
	}
	close(release)
	order := <-done
	if len(order) != n {
		t.Fatalf("emitted %d results, want %d", len(order), n)
	}
	for i, v := range order {
		if v != i {
			t.Fatalf("results emitted out of input order: %v", order)
		}
	}
}

func TestOrderedParallelRunsSeriallyWithOneWorker(t *testing.T) {
	var running, peak atomic.Int32
	var order []int
	orderedParallel(5, 1, func(i int) int {
		if c := running.Add(1); c > peak.Load() {
			peak.Store(c)
		}
		time.Sleep(time.Millisecond)
		running.Add(-1)
		return i
	}, func(_ int, v int) { order = append(order, v) })
	if peak.Load() != 1 || len(order) != 5 || order[0] != 0 || order[4] != 4 {
		t.Fatalf("one worker must run serially in order: peak=%d order=%v", peak.Load(), order)
	}
}
