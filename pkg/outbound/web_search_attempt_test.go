package outbound

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// cancelSearchOnAdmit simulates the lease going away while waiting for
// admission, after the tool has already prepared a request.
type cancelSearchOnAdmit struct {
	*searchAccountingBackend
	store    *fakeCapabilityStore
	cancelID string
}

func (b *cancelSearchOnAdmit) Admit(ctx context.Context, spec AdmissionSpec) (Decision, error) {
	d, err := b.MemoryBackend.Admit(ctx, spec)
	if d.Granted && spec.IntegrationID == b.cancelID {
		b.store.running = false
	}
	return d, err
}

func TestWebSearchCancellationDuringAdmission(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		wantSent int
	}{
		{"primary", firstSearchID, 0},
		{"fallback", secondSearchID, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := 0
			tool, store, resolver := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
				sent++
				return searchReply(503, ""), nil
			})
			i := resolver[tc.id]
			i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 3, 60
			resolver[tc.id] = i
			backend := &cancelSearchOnAdmit{
				searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend()},
				store:                   store, cancelID: tc.id,
			}
			tool.handler.Backend = backend
			msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
			if err != nil || !failed || !strings.Contains(msg, "not authorized") || sent != tc.wantSent {
				t.Fatalf("msg=%s failed=%t err=%v dispatched=%d", msg, failed, err, sent)
			}
			attempts := store.search.attempts
			if len(attempts) != tc.wantSent+1 || backend.releases != len(attempts) || attempts[len(attempts)-1].Outcome != "not_authorized" ||
				!slices.Equal(backend.outcomes, []CircuitBreakerOutcome{CircuitOutcomeNeutral}) {
				t.Fatalf("attempts=%+v releases=%d circuit=%v", attempts, backend.releases, backend.outcomes)
			}
		})
	}
}

type searchCleanupBackend struct {
	*searchAccountingBackend
	cooldown   time.Duration
	failWrites bool
}

func (b *searchCleanupBackend) RecordProviderCooldown(ctx context.Context, id string, revision int64, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.cooldown = delay
	if b.failWrites {
		return errors.New("cooldown unavailable")
	}
	return b.MemoryBackend.RecordProviderCooldown(ctx, id, revision, delay)
}

func (b *searchCleanupBackend) Release(ctx context.Context, id, lease string) error {
	if b.failWrites {
		return errors.New("release unavailable")
	}
	return b.searchAccountingBackend.Release(ctx, id, lease)
}

func TestWebSearchProviderCooldown(t *testing.T) {
	for _, tc := range []struct {
		name               string
		status             int
		retryAfter         string
		minDelay, maxDelay time.Duration
		stallCircuit       bool
	}{
		{"seconds", 429, "60", time.Minute, time.Minute, true},
		{"date", 503, "", 55 * time.Second, time.Minute, false},
		{"bounded", 429, "7200", maxProviderCooldown, maxProviderCooldown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool, store, resolver := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
				resp := searchReply(tc.status, "")
				value := tc.retryAfter
				if value == "" {
					value = time.Now().UTC().Add(time.Minute).Format(http.TimeFormat)
				}
				resp.Header.Set("Retry-After", value)
				return resp, nil
			})
			backend := &searchCleanupBackend{searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend(), stall: tc.stallCircuit}}
			tool.handler.Backend = backend
			i := resolver[firstSearchID]
			i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 3, 60
			resolver[firstSearchID] = i
			_, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
			if err != nil || !failed || backend.cooldown < tc.minDelay || backend.cooldown > tc.maxDelay || backend.releases != 1 ||
				len(store.search.attempts) != 1 || store.search.attempts[0].Outcome != "transient" {
				t.Fatalf("err=%v failed=%t cooldown=%v releases=%d audit=%+v", err, failed, backend.cooldown, backend.releases, store.search.attempts)
			}
			gate, err := backend.AllowProviderRequest(t.Context(), i.ID, i.PolicyRevision)
			if err != nil || gate.Allowed || gate.RetryAfter <= time.Second {
				t.Fatalf("gate=%+v err=%v", gate, err)
			}
			if n := testutil.ToFloat64(tool.cleanupErrors.WithLabelValues("brave", "circuit")); (n == 1) != tc.stallCircuit {
				t.Fatalf("circuit errors=%v", n)
			}
		})
	}
}

func TestWebSearchCleanupFailuresCounted(t *testing.T) {
	tool, store, _ := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		resp := searchReply(429, "")
		resp.Header.Set("Retry-After", "60")
		return resp, nil
	})
	tool.handler.Backend = &searchCleanupBackend{searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend()}, failWrites: true}
	_, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
	if err != nil || !failed || len(store.search.attempts) != 1 || store.search.attempts[0].Outcome != "transient" {
		t.Fatalf("err=%v failed=%t audit=%+v", err, failed, store.search.attempts)
	}
	for _, op := range []string{"cooldown", "release"} {
		if n := testutil.ToFloat64(tool.cleanupErrors.WithLabelValues("brave", op)); n != 1 {
			t.Errorf("%s errors=%v", op, n)
		}
	}
}
