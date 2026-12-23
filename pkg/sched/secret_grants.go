package sched

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ADR-20261110210000 §3 slice 3c-2: secretd opens an app's secrets for the
// app's owner node and for a peer the owner granted. This schedd is the
// owner of the apps it wakes; before it places an instance on another node it
// grants that node, and while the instance runs there it renews the grant, so
// the peer's vmmd can open the app's secrets (at wake and on live reload).

// SecretGrantRPC is secretd's GrantPeer, called with this node's identity.
type SecretGrantRPC interface {
	GrantPeer(ctx context.Context, appID, nodeName string, ttl time.Duration) (time.Time, error)
}

// SecretGrantTTL is how long one grant lasts; secretd clamps it to 1 h.
// The renew loop re-grants every SecretGrantRenewInterval, well inside it.
const (
	SecretGrantTTL           = time.Hour
	SecretGrantRenewInterval = 15 * time.Minute
	secretGrantTimeout       = 3 * time.Second
)

// secretGrantRetry is how soon a grant secretd did not answer is tried again,
// and how long creates go ahead without waiting for secretd meanwhile.
const secretGrantRetry = 15 * time.Second

type secretGrantKey struct{ appID, nodeID string }

// AppPlacement is one app with at least one instance on a node.
type AppPlacement struct{ AppID, NodeID string }

// SecretGrantor issues and renews this owner's peer grants.
type SecretGrantor struct {
	rpc       SecretGrantRPC
	ownNodeID string
	// nodeName maps a compute_nodes.id to its name, the CN secretd knows
	// the peer by.
	nodeName func(nodeID string) (string, bool)
	// placements lists where this owner's apps hold instances now.
	placements func() []AppPlacement
	now        func() time.Time
	log        *slog.Logger

	mu sync.Mutex
	// expires is each granted pair's expiry as secretd reported it.
	expires map[secretGrantKey]time.Time
	// downUntil is set while secretd does not answer: Ensure leaves the
	// grant to the renew loop instead of holding every create for the
	// timeout.
	downUntil time.Time
	// retry wakes the renew loop for a grant Ensure could not get.
	retry chan struct{}
}

// NewSecretGrantor returns a grantor for the owner node ownNodeID.
func NewSecretGrantor(rpc SecretGrantRPC, ownNodeID string, nodeName func(string) (string, bool),
	placements func() []AppPlacement, log *slog.Logger) *SecretGrantor {
	if log == nil {
		log = slog.Default()
	}
	return &SecretGrantor{rpc: rpc, ownNodeID: ownNodeID, nodeName: nodeName, placements: placements,
		now: time.Now, log: log, expires: map[secretGrantKey]time.Time{},
		retry: make(chan struct{}, 1)}
}

// Ensure grants nodeID the app's secrets before an instance is placed there.
// A grant with more than half its lifetime left is reused. Failure is
// logged, not returned: a peer that still opens secrets itself needs no
// grant, and one that asks secretd is refused with a clear error until the
// renew loop's retry succeeds.
func (g *SecretGrantor) Ensure(ctx context.Context, nodeID, appID string) {
	if g == nil || g.rpc == nil || appID == "" || nodeID == "" || nodeID == g.ownNodeID {
		return
	}
	key := secretGrantKey{appID, nodeID}
	if g.fresh(key) {
		return
	}
	g.mu.Lock()
	down := g.now().Before(g.downUntil)
	g.mu.Unlock()
	if down || !g.grant(ctx, key) {
		select {
		case g.retry <- struct{}{}:
		default: // a retry is already due
		}
	}
}

// fresh reports whether key's grant has more than half its lifetime left.
func (g *SecretGrantor) fresh(key secretGrantKey) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	exp, ok := g.expires[key]
	return ok && exp.Sub(g.now()) > SecretGrantTTL/2
}

// grant asks secretd once. It reports false when a retry soon may succeed:
// secretd did not answer. A refusal is an answer; the next regular renewal
// asks again.
func (g *SecretGrantor) grant(ctx context.Context, key secretGrantKey) bool {
	name, ok := g.nodeName(key.nodeID)
	if !ok || name == "" {
		g.log.Warn("sched: secret grant: peer has no node name", "app_id", key.appID, "node_id", key.nodeID)
		return true
	}
	callCtx, cancel := context.WithTimeout(ctx, secretGrantTimeout)
	defer cancel()
	exp, err := g.rpc.GrantPeer(callCtx, key.appID, name, SecretGrantTTL)
	if err != nil {
		g.log.Warn("sched: secret grant refused or failed", "app_id", key.appID, "node", name, "err", err)
		if secretGrantRefused(err) {
			return true
		}
		if ctx.Err() == nil { // a canceled create says nothing about secretd
			g.mu.Lock()
			g.downUntil = g.now().Add(secretGrantRetry)
			g.mu.Unlock()
		}
		return false
	}
	g.mu.Lock()
	g.expires[key], g.downUntil = exp, time.Time{}
	g.mu.Unlock()
	return true
}

// secretGrantRefused reports an answer that asking again soon will not change.
func secretGrantRefused(err error) bool {
	switch status.Code(err) {
	case codes.PermissionDenied, codes.Unauthenticated, codes.NotFound, codes.InvalidArgument, codes.FailedPrecondition:
		return true
	}
	return false
}

// Renew grants every peer this owner's apps hold an instance on, and forgets
// the rest; an unrenewed grant expires on its own within SecretGrantTTL. It
// reads the placements, not the grants issued so far: an instance outlives a
// schedd restart, and its peer may open a value at any request (a consumer's
// credential), not only at wake.
func (g *SecretGrantor) Renew(ctx context.Context) { g.renew(ctx, false) }

// renew is Renew; with missing, it skips grants that are still fresh. It
// stops at the first grant secretd does not answer and reports false.
func (g *SecretGrantor) renew(ctx context.Context, missing bool) bool {
	if g == nil || g.rpc == nil || g.placements == nil {
		return true
	}
	live := map[secretGrantKey]bool{}
	for _, p := range g.placements() {
		if p.AppID == "" || p.NodeID == "" || p.NodeID == g.ownNodeID {
			continue
		}
		live[secretGrantKey{p.AppID, p.NodeID}] = true
	}
	g.mu.Lock()
	for key := range g.expires {
		if !live[key] {
			delete(g.expires, key)
		}
	}
	g.mu.Unlock()
	for key := range live {
		if missing && g.fresh(key) {
			continue
		}
		if !g.grant(ctx, key) {
			return false
		}
	}
	return true
}

// Run renews grants now and then every SecretGrantRenewInterval until ctx
// ends, and retries soon after one secretd did not answer. Start it once the
// ledger is seeded, so the first pass sees the instances a restart left
// running.
func (g *SecretGrantor) Run(ctx context.Context) {
	ok := g.renew(ctx, false)
	for {
		wait := SecretGrantRenewInterval
		if !ok {
			wait = secretGrantRetry
		}
		t := time.NewTimer(wait)
		retrying := !ok
		for fired := false; !fired; {
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-g.retry:
				if !retrying {
					retrying = true
					t.Reset(secretGrantRetry)
				}
			case <-t.C:
				fired = true
			}
		}
		ok = g.renew(ctx, retrying)
	}
}
