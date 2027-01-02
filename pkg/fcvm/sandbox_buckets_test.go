package fcvm

import (
	"testing"
	"time"
)

// A session that keeps all its streams busy must not keep another session of
// the account away from its folders.
func TestBucketStreamsAreSharedFairly(t *testing.T) {
	b := newBucketStreams(4, 6)
	ended := make(chan string, 16)
	add := func(account, instance string) (func(), bool) {
		return b.add(account, instance, func() { ended <- instance })
	}
	var last func()
	for range 4 {
		done, ok := add("acct", "busy")
		if !ok {
			t.Fatal("refused below the session's cap")
		}
		last = done
	}
	if _, ok := add("acct", "busy"); ok {
		t.Fatal("a session went past its cap")
	}
	for range 3 { // the third is past the account's cap
		if _, ok := add("acct", "late"); !ok {
			t.Fatal("a session with fewer streams was locked out")
		}
	}
	select {
	case got := <-ended:
		if got != "busy" {
			t.Fatalf("ended a stream of %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no stream was ended for the other session")
	}
	// 3 and 3: neither takes from the other, but a third session does.
	for _, instance := range []string{"busy", "late"} {
		if _, ok := add("acct", instance); ok {
			t.Errorf("%s took a stream at an equal share", instance)
		}
	}
	if _, ok := add("acct", "third"); !ok {
		t.Error("a third session was locked out")
	}
	if _, ok := add("other", "vm"); !ok {
		t.Error("another account was refused")
	}
	last()
	last() // a stream that ended twice is counted once
	total := 0
	for _, streams := range b.accounts["acct"] {
		total += len(streams)
	}
	if total != 5 {
		t.Errorf("%d streams counted, want 5", total)
	}
}
