package sandboxbucket

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// idleAfter forgets a session or account that has asked for nothing this long.
const idleAfter = 10 * time.Minute

// sessions holds the request rates of the node's sessions and accounts.
type sessions struct {
	mu      sync.Mutex
	session map[string]*session
	account map[string]*account
	sweptAt time.Time
}

type session struct {
	rate     *rate.Limiter
	reads    chan struct{}
	recorded map[string]time.Time
	usedAt   time.Time
}

type account struct {
	rate   *rate.Limiter
	usedAt time.Time
}

func (s *sessions) of(sandboxID, accountID string, now time.Time) (*session, *account) {
	if s.session == nil {
		s.session, s.account = map[string]*session{}, map[string]*account{}
	}
	if now.Sub(s.sweptAt) > time.Minute {
		s.sweptAt = now
		for id, v := range s.session {
			if now.Sub(v.usedAt) > idleAfter && len(v.reads) == 0 {
				delete(s.session, id)
			}
		}
		for id, v := range s.account {
			if now.Sub(v.usedAt) > idleAfter {
				delete(s.account, id)
			}
		}
	}
	one, ok := s.session[sandboxID]
	if !ok {
		one = &session{rate: rate.NewLimiter(api.SandboxBucketRequestsPerSecond, api.SandboxBucketRequestBurst),
			reads: make(chan struct{}, api.SandboxBucketReadsInFlight), recorded: map[string]time.Time{}}
		s.session[sandboxID] = one
	}
	all, ok := s.account[accountID]
	if !ok {
		all = &account{rate: rate.NewLimiter(api.SandboxBucketAccountRequestsPerSecond, api.SandboxBucketAccountRequestBurst)}
		s.account[accountID] = all
	}
	one.usedAt, all.usedAt = now, now
	return one, all
}

// enter waits for a place among the session's reads and for both rates, at
// most SandboxBucketWaitSec. waited says it had to.
func (s *sessions) enter(ctx context.Context, sandboxID, accountID string, now time.Time) (release func(), waited bool, err error) {
	s.mu.Lock()
	one, all := s.of(sandboxID, accountID, now)
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, api.SandboxBucketWaitSec*time.Second)
	defer cancel()
	select {
	case one.reads <- struct{}{}:
	default:
		waited = true
		select {
		case one.reads <- struct{}{}:
		case <-ctx.Done():
			return nil, true, ctx.Err()
		}
	}
	release = func() { <-one.reads }
	for _, l := range []*rate.Limiter{one.rate, all.rate} {
		if l.Allow() {
			continue
		}
		waited = true
		if err := l.Wait(ctx); err != nil {
			release()
			return nil, true, err
		}
	}
	return release, waited, nil
}

// recordDue reports whether what was not recorded in the last minute.
func (s *sessions) recordDue(sandboxID, accountID, what string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	one, _ := s.of(sandboxID, accountID, now)
	if last, ok := one.recorded[what]; ok && now.Sub(last) < time.Minute {
		return false
	}
	one.recorded[what] = now
	return true
}

// credentials holds the credentials of the node's folders. A key names the
// instance too, so a session that resumed elsewhere, or again here, gets its
// own.
type credentials struct {
	group singleflight.Group

	mu   sync.Mutex
	held map[agentstore.SandboxBucketRead]heldCredential
}

type heldCredential struct {
	Credential
	renewAt time.Time
}

func (c *credentials) get(ctx context.Context, m agentstore.SandboxBucketRead, now time.Time,
	issue func(context.Context, agentstore.SandboxBucketRead) (Credential, error)) (Credential, error) {
	c.mu.Lock()
	cred, ok := c.held[m]
	c.mu.Unlock()
	if ok && now.Before(cred.renewAt) && now.Before(cred.ExpiresAt) {
		return cred.Credential, nil
	}
	key := m.SandboxID + "\x00" + m.AccountID + "\x00" + m.NodeID + "\x00" + m.Instance + "\x00" + string(rune('0'+m.Position))
	// One caller asks for all that wait, so its own cancellation must not end it.
	done := c.group.DoChan(key, func() (any, error) {
		started := time.Now()
		cred, err := issue(context.WithoutCancel(ctx), m)
		c.mu.Lock()
		defer c.mu.Unlock()
		if errors.Is(err, errDenied) {
			delete(c.held, m)
			return Credential{}, err
		}
		if err != nil {
			// The control plane may be restarting; the old one still works.
			later := now.Add(time.Since(started))
			if old, ok := c.held[m]; ok && later.Before(old.ExpiresAt) {
				old.renewAt = later.Add(renewRetry)
				c.held[m] = old
				return old.Credential, nil
			}
			return Credential{}, err
		}
		if c.held == nil {
			c.held = map[agentstore.SandboxBucketRead]heldCredential{}
		}
		for k, v := range c.held {
			if !now.Before(v.ExpiresAt) {
				delete(c.held, k)
			}
		}
		c.held[m] = heldCredential{cred, cred.ExpiresAt.Add(-renewBefore)}
		return cred, nil
	})
	select {
	case <-ctx.Done():
		return Credential{}, ctx.Err()
	case res := <-done:
		cred, _ := res.Val.(Credential)
		return cred, res.Err
	}
}

// drop forgets cred if it is still the one held.
func (c *credentials) drop(m agentstore.SandboxBucketRead, cred Credential) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held[m].AccessKeyID == cred.AccessKeyID {
		delete(c.held, m)
	}
}
