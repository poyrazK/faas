package sandboxes

import (
	"sync"
	"time"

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

// accountPace is a bucket of perMinute sessions that refills evenly.
type accountPace struct {
	perMinute int
	left      float64
	at        time.Time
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
		a = &accountPace{perMinute: perMinute, left: float64(perMinute), at: now}
		p.accounts[id] = a
	}
	if since := now.Sub(a.at); since > 0 {
		a.left = min(float64(perMinute), a.left+since.Minutes()*float64(perMinute))
		a.at = now
	}
	need := float64(n)
	switch {
	case n > perMinute:
		// More than a whole minute's sessions in one request.
		return time.Minute, false
	case a.left < need:
		return time.Duration((need - a.left) / float64(perMinute) * float64(time.Minute)), false
	}
	a.left -= need
	return 0, true
}

// giveBack returns n sessions the store did not start.
func (p *createPacer) giveBack(id string, n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if a := p.accounts[id]; a != nil {
		a.left = min(float64(a.perMinute), a.left+float64(n))
	}
}

// createPace refuses n new sessions that would pass the account's pace. It
// is the last check before the store, so a request refused earlier, or a
// get_or_create that finds its session, uses none of it; a caller whose
// store then starts nothing calls unpace.
func (h *Handler) createPace(acct state.Account, n int) *api.Problem {
	perMinute := api.SandboxCreatesPerMinute[acct.Plan.PlanIndex()]
	if wait, ok := h.creates.take(acct.ID, perMinute, n, h.now()); !ok {
		return api.ErrSandboxCreateRate(acct.Plan, perMinute, wait)
	}
	return nil
}

// unpace gives back the pace of n sessions the store refused: a cap on open
// sessions, a taken name or a store fault started no VM.
func (h *Handler) unpace(acct state.Account, n int) { h.creates.giveBack(acct.ID, n) }
