// adr: 570 — declared streaming idle/session limits and deadline detachment.
package gateway

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reqbudget"
)

func TestGRPCSessionEvidenceUsesMessageBoundaries(t *testing.T) {
	var messages grpcSessionMessages
	unary := []byte{0, 0, 0, 0, 3, 'a', 'b', 'c'}
	for _, chunk := range [][]byte{unary[:2], unary[2:6], unary[6:]} {
		if messages.observe(chunk) {
			t.Fatal("one fragmented unary message was classified as streaming")
		}
	}
	second := []byte{1, 0, 0, 0, 0}
	if messages.observe(second[:4]) || !messages.observe(second[4:]) || messages.observe(second) {
		t.Fatal("a complete second message header must mark the stream exactly once")
	}
}

func TestNewStreamSessionDetachesRequestBudget(t *testing.T) {
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	budgetCtx, budgetCancel, _ := reqbudget.WithRemaining(parent, 100*time.Millisecond, 100*time.Millisecond, "forward", "GET:/stream")
	defer budgetCancel()

	ctx, detach, _, cancel := newStreamSession(budgetCtx, time.Second, time.Second)
	defer cancel()
	detach()

	select {
	case <-ctx.Done():
		t.Fatal("stream session was canceled by the detached request budget")
	case <-time.After(150 * time.Millisecond):
	}

	parentCancel()
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("stream session error = %v, want canceled", ctx.Err())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("stream session did not preserve parent cancellation")
	}
}

func TestNewStreamSessionIdleTimeoutResetsOnActivity(t *testing.T) {
	ctx, _, touch, cancel := newStreamSession(context.Background(), 0, 100*time.Millisecond)
	defer cancel()

	for i := 0; i < 3; i++ {
		time.Sleep(40 * time.Millisecond)
		touch()
		select {
		case <-ctx.Done():
			t.Fatal("active stream was canceled before its idle timeout")
		default:
		}
	}

	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("idle stream error = %v, want canceled", ctx.Err())
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("idle stream did not close after its quiet-period timeout")
	}
}

func TestNewStreamSessionCeilingSurvivesDetach(t *testing.T) {
	budgetCtx, budgetCancel, _ := reqbudget.WithRemaining(context.Background(), 20*time.Millisecond, time.Second, "forward", "GET:/stream")
	defer budgetCancel()
	ctx, detach, _, cancel := newStreamSession(budgetCtx, 100*time.Millisecond, time.Second)
	defer cancel()
	detach()
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 50*time.Millisecond {
		t.Fatalf("transport deadline = %v, present=%v; want independent ceiling", deadline, ok)
	}
	select {
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("session error = %v, want ceiling expiry", ctx.Err())
		}
	case <-time.After(time.Second):
		t.Fatal("detached session lost its independent ceiling")
	}
}

func TestIsLongLivedResponse(t *testing.T) {
	for _, tc := range []struct {
		statusCode int
		status     string
		want       bool
	}{
		{http.StatusOK, string(api.StreamingStatusStreaming), true},
		{http.StatusSwitchingProtocols, string(api.StreamingStatusUpgradeBypass), true},
		{http.StatusOK, string(api.StreamingStatusAcceptJSONDowngrade), false},
		{http.StatusBadGateway, string(api.StreamingStatusStreaming), false},
		{http.StatusOK, "", false},
	} {
		h := make(http.Header)
		h.Set(api.StreamingStatusHeader, tc.status)
		if tc.status == string(api.StreamingStatusStreaming) || tc.status == string(api.StreamingStatusUpgradeBypass) {
			h.Set(trafficResponseSessionHeader, "long-lived")
		}
		if got := isLongLivedResponse(tc.statusCode, h); got != tc.want {
			t.Errorf("status %q: isLongLivedResponse = %v, want %v", tc.status, got, tc.want)
		}
	}
}
