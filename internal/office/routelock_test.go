package office

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A burst of router passes while one runs: they return at once, and the
// running one makes exactly one more pass for all of them.
func TestCoalescedRoute(t *testing.T) {
	h, _ := testHive(t)
	var runs atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan bool)
	go func() {
		done <- Coalesced(h, func() {
			if runs.Add(1) == 1 {
				close(started)
				<-release
			}
		})
	}()
	<-started
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if Coalesced(h, func() { runs.Add(1) }) {
				t.Error("a queued pass ran beside the holder")
			}
		}()
	}
	wg.Wait()
	close(release)
	if !<-done {
		t.Fatal("holder did not run")
	}
	if n := runs.Load(); n != 2 {
		t.Fatalf("passes: %d, want 2 (one + one for the burst)", n)
	}
	// Alone, a pass runs once.
	runs.Store(0)
	if !Coalesced(h, func() { runs.Add(1) }) || runs.Load() != 1 {
		t.Fatalf("alone: %d", runs.Load())
	}
}

// A pass routes the mail, which takes the hive's own route lock: the pass
// lock must be another file, or the pass waits for itself forever.
func TestCoalescedPassCanRoute(t *testing.T) {
	h, _ := testHive(t)
	done := make(chan struct{})
	go func() {
		Coalesced(h, func() { _ = h.Route(nil) })
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a pass that routes never ends")
	}
}
