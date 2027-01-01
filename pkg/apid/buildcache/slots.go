package buildcache

import (
	"context"
	"sync"
	"time"

	store "github.com/onebox-faas/faas/pkg/state/buildcache"
)

// slots bounds concurrent transfers, for the process and for each account.
type slots struct {
	all        chan struct{}
	perAccount int
	mu         sync.Mutex
	accounts   map[string]*accountSlots
}

type accountSlots struct {
	slot chan struct{}
	refs int
}

func newSlots(all, perAccount int) *slots {
	return &slots{all: make(chan struct{}, all), perAccount: perAccount, accounts: map[string]*accountSlots{}}
}

// acquire waits up to wait for a slot and returns what gives it back.
func (s *slots) acquire(ctx context.Context, accountID string, wait time.Duration) (func(), bool) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	a := s.account(accountID)
	// The account's own slot comes first, so waiting for it holds none of
	// the shared ones.
	select {
	case a.slot <- struct{}{}:
	case <-ctx.Done():
		s.leave(accountID)
		return nil, false
	}
	select {
	case s.all <- struct{}{}:
	case <-ctx.Done():
		<-a.slot
		s.leave(accountID)
		return nil, false
	}
	return func() {
		<-s.all
		<-a.slot
		s.leave(accountID)
	}, true
}

func (s *slots) account(id string) *accountSlots {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.accounts[id]
	if a == nil {
		a = &accountSlots{slot: make(chan struct{}, s.perAccount)}
		s.accounts[id] = a
	}
	a.refs++
	return a
}

func (s *slots) leave(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.accounts[id]; a != nil {
		if a.refs--; a.refs == 0 {
			delete(s.accounts, id)
		}
	}
}

// stats collects counts between writes, so a hit does not cost a write.
type stats struct {
	mu      sync.Mutex
	pending map[string]store.Activity
}

func newStats() *stats { return &stats{pending: map[string]store.Activity{}} }

func (s *stats) add(accountID string, a store.Activity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.pending[accountID]
	t.Hits += a.Hits
	t.Misses += a.Misses
	t.Uploads += a.Uploads
	t.DownloadedBytes += a.DownloadedBytes
	t.UploadedBytes += a.UploadedBytes
	t.SavedMS += a.SavedMS
	s.pending[accountID] = t
}

func (s *stats) take() map[string]store.Activity {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.pending
	s.pending = map[string]store.Activity{}
	return out
}
