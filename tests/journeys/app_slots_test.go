package journeys

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// errAppSlotDeadlock means no slot can ever free up for the caller.
var errAppSlotDeadlock = errors.New("every app slot is held by a journey that is itself waiting for one: " +
	"free deployed apps on the account or raise --max-apps")

// appSlots bounds the test apps a run holds at once. A journey may ask for
// another app, or for the shared probe, while it holds one, so waiting can
// deadlock. A test releases its slots only after its subtests end, so a
// holder is stuck when it or a subtest of it waits. Once every holder is
// stuck, one of them fails and frees its slots instead of all waiting
// forever.
type appSlots struct {
	mu            sync.Mutex
	changed       *sync.Cond
	total         int
	held          map[string]int // by test name
	waiting       map[string]int // by test name
	shared        bool           // the shared probe holds a slot until the run ends
	sharedWaiters int
}

func newAppSlots(total int) *appSlots {
	s := &appSlots{total: total, held: map[string]int{}, waiting: map[string]int{}}
	s.changed = sync.NewCond(&s.mu)
	return s
}

// acquire waits for a slot for an app of the test's own.
func (s *appSlots) acquire(test string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A free slot goes to the shared probe first: more journeys need it.
	if err := s.wait(test, func() bool { return s.free() > 0 && s.sharedWaiters == 0 }); err != nil {
		return err
	}
	s.held[test]++
	return nil
}

// acquireShared waits until the shared probe has its slot.
func (s *appSlots) acquireShared(test string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sharedWaiters++
	err := s.wait(test, func() bool { return s.shared || s.free() > 0 })
	s.sharedWaiters--
	if err == nil {
		s.shared = true
	}
	s.changed.Broadcast()
	return err
}

func (s *appSlots) release(test string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held[test]--; s.held[test] <= 0 {
		delete(s.held, test)
	}
	s.changed.Broadcast()
}

func (s *appSlots) free() int {
	used := 0
	if s.shared {
		used = 1
	}
	for _, n := range s.held {
		used += n
	}
	return s.total - used
}

// wait blocks until ready, or fails when test must give way. mu is held.
func (s *appSlots) wait(test string, ready func() bool) error {
	if ready() {
		return nil
	}
	s.waiting[test]++
	defer func() {
		if s.waiting[test]--; s.waiting[test] == 0 {
			delete(s.waiting, test)
		}
	}()
	s.changed.Broadcast() // this wait may complete a deadlock
	for !ready() {
		if s.mustGiveWay(test) {
			return errAppSlotDeadlock
		}
		s.changed.Wait()
	}
	return nil
}

// mustGiveWay reports a deadlock that test's failure would help resolve:
// test is under a holder, or no holder is left to free a slot.
func (s *appSlots) mustGiveWay(test string) bool {
	if s.free() > 0 {
		return false
	}
	underHolder := false
	for holder := range s.held {
		stuck := false
		for waiter := range s.waiting {
			stuck = stuck || withinTest(waiter, holder)
		}
		if !stuck {
			return false
		}
		underHolder = underHolder || withinTest(test, holder)
	}
	return underHolder || len(s.held) == 0
}

func withinTest(test, parent string) bool {
	return test == parent || strings.HasPrefix(test, parent+"/")
}

func TestHarnessAppSlots(t *testing.T) {
	// start runs acquire in the background and reports its result.
	start := func(f func(string) error, test string) chan error {
		done := make(chan error, 1)
		go func() { done <- f(test) }()
		return done
	}
	result := func(t *testing.T, done chan error) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			t.Fatal("still waiting for an app slot")
			return nil
		}
	}
	waits := func(t *testing.T, s *appSlots, test string) {
		t.Helper()
		for range 1000 {
			s.mu.Lock()
			n := s.waiting[test]
			s.mu.Unlock()
			if n > 0 {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("%s should be waiting", test)
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Run("every slot is usable when nothing needs the probe", func(t *testing.T) {
		s := newAppSlots(2)
		must(t, s.acquire("A"))
		must(t, s.acquire("A"))
	})
	t.Run("one slot is enough for the probe alone", func(t *testing.T) {
		s := newAppSlots(1)
		must(t, s.acquireShared("A"))
		must(t, s.acquireShared("B"))
	})
	t.Run("a waiter gets a released slot", func(t *testing.T) {
		s := newAppSlots(1)
		must(t, s.acquire("A"))
		b := start(s.acquire, "B")
		waits(t, s, "B")
		s.release("A")
		must(t, result(t, b))
	})
	t.Run("holder waiting for the probe on the only slot fails", func(t *testing.T) {
		s := newAppSlots(1)
		must(t, s.acquire("A"))
		b := start(s.acquire, "B")
		waits(t, s, "B")
		if err := s.acquireShared("A/step"); !errors.Is(err, errAppSlotDeadlock) {
			t.Fatalf("A should give way: %v", err)
		}
		s.release("A")
		must(t, result(t, b))
	})
	t.Run("one of two stuck holders gives way", func(t *testing.T) {
		s := newAppSlots(2)
		must(t, s.acquire("A"))
		must(t, s.acquire("B"))
		a := start(s.acquireShared, "A/step")
		waits(t, s, "A/step")
		b := start(s.acquireShared, "B/step")
		var err error
		other, name := b, "A"
		select {
		case err = <-a:
		case err = <-b:
			other, name = a, "B"
		case <-time.After(10 * time.Second):
			t.Fatal("deadlock not detected")
		}
		if !errors.Is(err, errAppSlotDeadlock) {
			t.Fatal(err)
		}
		s.release(name)
		must(t, result(t, other))
	})
	t.Run("a sibling subtest that can finish is not a deadlock", func(t *testing.T) {
		s := newAppSlots(1)
		must(t, s.acquire("A/one"))
		two := start(s.acquire, "A/two")
		waits(t, s, "A/two")
		s.release("A/one")
		must(t, result(t, two))
	})
	t.Run("an own app fails when the probe holds the only slot", func(t *testing.T) {
		s := newAppSlots(1)
		must(t, s.acquireShared("A"))
		if err := s.acquire("A"); !errors.Is(err, errAppSlotDeadlock) {
			t.Fatalf("no slot can free up: %v", err)
		}
	})
}
