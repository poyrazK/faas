package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// ADR-1343 §6: an inactive node withdraws its local path as a planned route.
// An unreadable registry without cached membership uses the fallback path.
//
// adr: 1343
func TestLocalFirstDialerWithdrawsWhileTheNodeIsDrained(t *testing.T) {
	target := &url.URL{Scheme: "http", Host: "gatewayd-internal"}
	var poolDials int
	pool := dialerFunc(func(context.Context, string) (net.Conn, error) {
		poolDials++
		c, _ := net.Pipe()
		return c, nil
	})
	address := "tcp://127.0.0.1:8080"
	active := state.ComputeNode{Name: "cn-1", Active: true, GatewayTargetURL: &address}
	peer := state.ComputeNode{Name: "cn-2", Active: true, GatewayTargetURL: &address}
	for _, tc := range []struct {
		name          string
		nodeName      string
		registry      fakeComputeGatewayStore
		wantLocal     bool
		wantDrained   bool
		wantFallbacks float64
	}{
		{name: "active", nodeName: "cn-1", registry: fakeComputeGatewayStore{nodes: []state.ComputeNode{active, peer}}, wantLocal: true},
		{name: "drained", nodeName: "cn-1", registry: fakeComputeGatewayStore{nodes: []state.ComputeNode{peer}}, wantDrained: true},
		{name: "drained with no other node", nodeName: "cn-1", wantDrained: true},
		{name: "registry unreadable", nodeName: "cn-1", registry: fakeComputeGatewayStore{err: errors.New("registry unavailable")}, wantFallbacks: 1},
		{name: "no node name", registry: fakeComputeGatewayStore{nodes: []state.ComputeNode{peer}}, wantDrained: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newEdgeMetrics()
			inventory := newComputeGatewayPool(tc.registry, quietEdgeLog()).(*computeGatewayPool)
			d := newLocalFirstDialer(healthServer(t, http.StatusOK), pool, target, m, quietEdgeLog()).
				withDrainWatch(tc.nodeName, inventory)
			d.checkLocal(context.Background())
			if got := d.drained.Load(); got != tc.wantDrained {
				t.Fatalf("drained = %v, want %v", got, tc.wantDrained)
			}
			if got := testutil.ToFloat64(m.nodeDrained) == 1; got != tc.wantDrained {
				t.Fatalf("node_drained gauge = %v, want %v", testutil.ToFloat64(m.nodeDrained), tc.wantDrained)
			}
			if got := testutil.ToFloat64(m.localReady) == 1; got != tc.wantLocal {
				t.Fatalf("local_gateway_ready = %v, want %v", got, tc.wantLocal)
			}
			poolDials = 0
			c, err := d.DialContext(context.Background(), target.String())
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			_ = c.Close()
			wantPool := 0
			if !tc.wantLocal {
				wantPool = 1
			}
			if poolDials != wantPool {
				t.Fatalf("pool dials = %d, want %d", poolDials, wantPool)
			}
			if got := testutil.ToFloat64(m.fallbacks); got != tc.wantFallbacks {
				t.Fatalf("fallbacks = %v, want %v", got, tc.wantFallbacks)
			}
		})
	}
}

func TestLocalFirstDialerExpiresMembershipDuringRegistryOutage(t *testing.T) {
	ctx := t.Context()
	target := acceptingTarget(t)
	store := &switchableComputeGatewayStore{}
	active := []state.ComputeNode{{Name: "local", Active: true, GatewayTargetURL: &target}}
	store.set(active, nil)
	pool := newComputeGatewayPool(store, quietEdgeLog()).(*computeGatewayPool)
	d := newLocalFirstDialer(healthServer(t, http.StatusOK), pool,
		&url.URL{Scheme: "http", Host: "gatewayd-internal"}, newEdgeMetrics(), quietEdgeLog()).withDrainWatch("local", pool)
	d.checkLocal(ctx)
	lease := d.localLease.Load()
	store.set(nil, errors.New("registry unavailable"))
	pool.invalidate()
	d.checkLocal(ctx)
	if !d.canRouteLocal() || !d.localLease.Load().Equal(*lease) {
		t.Fatal("last-known membership should remain usable with its original expiry")
	}

	// Request-time checks must enforce expiry between health checks.
	afterExpiry := computeGatewayPoolStaleTTL + time.Second
	expire(pool, afterExpiry)
	expired := lease.Add(-afterExpiry)
	d.localLease.Store(&expired)
	conn, err := d.DialContext(ctx, "")
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, gateway.ErrNoComputeCapacity) {
		t.Fatalf("direct dial after membership expiry = %v, want no capacity", err)
	}
	if _, err := d.PickUpstream(ctx, gateway.DialRecordFrom(ctx), nil); !errors.Is(err, gateway.ErrNoComputeCapacity) {
		t.Fatalf("pooled pick after membership expiry = %v, want no capacity", err)
	}
	d.checkLocal(ctx)
	if d.canRouteLocal() {
		t.Fatal("an expired inventory reopened the local gateway")
	}

	store.set([]state.ComputeNode{{Name: "peer", Active: true, GatewayTargetURL: &target}}, nil)
	d.checkLocal(ctx)
	upstream, err := d.PickUpstream(ctx, gateway.DialRecordFrom(ctx), nil)
	if err != nil || upstream.Node != "peer" || !d.drained.Load() {
		t.Fatalf("pick while local node is drained = %+v, %v", upstream, err)
	}
	store.set(nil, errors.New("registry unavailable"))
	expire(pool, afterExpiry)
	d.checkLocal(ctx)
	if d.canRouteLocal() {
		t.Fatal("an unreadable registry reopened the withdrawn local gateway")
	}
	store.set(active, nil)
	d.checkLocal(ctx)
	if !d.canRouteLocal() {
		t.Fatal("confirmed membership should restore local routing")
	}
}

type orderedComputeGatewayReads struct {
	calls         atomic.Int32
	started       chan struct{}
	resume        chan struct{}
	before, after []state.ComputeNode
}

func (s *orderedComputeGatewayReads) ActiveComputeNodes(ctx context.Context) ([]state.ComputeNode, error) {
	switch s.calls.Add(1) {
	case 1:
		return s.before, nil
	case 2:
		close(s.started)
		select {
		case <-s.resume:
			return s.before, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	default:
		return s.after, nil
	}
}

func TestLocalFirstDialerDoesNotRestoreSupersededMembership(t *testing.T) {
	for _, test := range []struct {
		name       string
		invalidate bool
	}{
		{name: "invalidation", invalidate: true},
		{name: "overlapping reads"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			address := "tcp://127.0.0.1:8080"
			local := state.ComputeNode{Name: "local", Active: true, GatewayTargetURL: &address}
			peer := state.ComputeNode{Name: "peer", Active: true, GatewayTargetURL: &address}
			store := &orderedComputeGatewayReads{
				started: make(chan struct{}), resume: make(chan struct{}),
				before: []state.ComputeNode{local, peer}, after: []state.ComputeNode{peer},
			}
			pool := newComputeGatewayPool(store, quietEdgeLog()).(*computeGatewayPool)
			dialer := newLocalFirstDialer(healthServer(t, http.StatusOK), pool,
				&url.URL{Scheme: "http", Host: "gatewayd-internal"}, newEdgeMetrics(), quietEdgeLog()).
				withDrainWatch(local.Name, pool)
			dialer.checkLocal(ctx)
			if !dialer.canRouteLocal() {
				t.Fatal("initial registry did not admit the local gateway")
			}
			expire(pool, computeGatewayPoolTTL+time.Second)
			if _, err := pool.snapshot(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case <-store.started:
			case <-time.After(time.Second):
				t.Fatal("background refresh did not start")
			}
			if test.invalidate {
				pool.invalidate()
			} else if _, err := pool.refresh(ctx); err != nil {
				t.Fatal(err)
			}
			dialer.checkLocal(ctx)
			if dialer.canRouteLocal() || !dialer.drained.Load() {
				t.Fatal("new registry snapshot did not withdraw the local gateway")
			}
			close(store.resume)
			waitBackgroundRefresh(t, pool)
			dialer.checkLocal(ctx)
			upstream, err := dialer.PickUpstream(ctx, gateway.DialRecordFrom(ctx), nil)
			if err != nil || upstream.Node != peer.Name || dialer.canRouteLocal() || store.calls.Load() != 3 {
				t.Fatalf("superseded read reopened local routing: upstream=%+v, reads=%d, error=%v", upstream, store.calls.Load(), err)
			}
		})
	}
}
