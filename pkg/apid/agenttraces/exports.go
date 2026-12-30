package agenttraces

import (
	"context"
	"sync"

	"github.com/onebox-faas/faas/pkg/api"
)

// exports bounds the exports that apid works on. Uploads are bounded for each
// account alone, so that slow ones hold up nobody else. An export may be 4 MB
// of text to redact, so few are stored at once, and one of each account: the
// store takes an account's exports in turn anyway.
type exports struct {
	mu       sync.Mutex
	accounts map[string]*accountExports
	active   chan struct{}
}

type accountExports struct {
	open int
	turn chan struct{}
}

// enter admits an upload of the account. leave is nil when it has too many.
func (e *exports) enter(accountID string) (a *accountExports, leave func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.accounts == nil {
		e.accounts = map[string]*accountExports{}
		e.active = make(chan struct{}, api.AgentTraceExportsActive)
	}
	a = e.accounts[accountID]
	if a == nil {
		a = &accountExports{turn: make(chan struct{}, 1)}
		e.accounts[accountID] = a
	}
	if a.open >= api.AgentTraceExportsPerAccount {
		return nil, nil
	}
	a.open++
	return a, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if a.open--; a.open == 0 {
			delete(e.accounts, accountID)
		}
	}
}

// start waits until an uploaded export may be stored. done is nil when it
// waited too long.
func (e *exports) start(ctx context.Context, a *accountExports) (done func()) {
	ctx, cancel := context.WithTimeout(ctx, api.AgentTraceExportWait)
	defer cancel()
	select {
	case a.turn <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	select {
	case e.active <- struct{}{}:
		return func() { <-e.active; <-a.turn }
	case <-ctx.Done():
		<-a.turn
		return nil
	}
}
