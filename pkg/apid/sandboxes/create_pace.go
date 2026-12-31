package sandboxes

import (
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// createPacer paces each account's new sessions on this host
// (api.SandboxCreatesPerMinute). The caps on open sessions do not bound
// churn: an account that closes each session as it opens the next stays
// under them while every create costs a VM start.
type createPacer struct {
	mu       sync.Mutex
	accounts map[string]*accountPace
}

type accountPace struct {
	perMinute int
	limiter   *rate.Limiter
}

// take admits n new sessions for the account now, or says how long until
// the pace has room for them. A plan change takes effect at once.
func (p *createPacer) take(id string, perMinute, n int, now time.Time) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.accounts == nil || len(p.accounts) > 10_000 {
		p.accounts = map[string]*accountPace{}
	}
	a := p.accounts[id]
	if a == nil || a.perMinute != perMinute {
		a = &accountPace{perMinute: perMinute, limiter: rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)}
		p.accounts[id] = a
	}
	res := a.limiter.ReserveN(now, n)
	if !res.OK() {
		// More than a whole minute's sessions in one request.
		return time.Minute, false
	}
	if wait := res.DelayFrom(now); wait > 0 {
		res.CancelAt(now)
		return wait, false
	}
	return 0, true
}

// createPace refuses n new sessions that would pass the account's pace. It
// is the last check before the store, so a request refused for another
// reason, or a get_or_create that finds its session, uses none of it.
func (h *Handler) createPace(acct state.Account, n int) *api.Problem {
	perMinute := api.SandboxCreatesPerMinute[acct.Plan.PlanIndex()]
	if wait, ok := h.creates.take(acct.ID, perMinute, n, h.now()); !ok {
		return api.ErrSandboxCreateRate(acct.Plan, perMinute, wait)
	}
	return nil
}
