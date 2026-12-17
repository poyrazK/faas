package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// Change state while waiting for admission, after request preparation.
type changeSearchOnAdmit struct {
	*searchAccountingBackend
	change func()
	id     string
}

func (b *changeSearchOnAdmit) Admit(ctx context.Context, spec AdmissionSpec) (Decision, error) {
	d, err := b.MemoryBackend.Admit(ctx, spec)
	if d.Granted && spec.IntegrationID == b.id {
		b.change()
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
			backend := &changeSearchOnAdmit{
				searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend()},
				change:                  func() { store.running = false }, id: tc.id,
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
			want := "transient"
			if tc.status == http.StatusTooManyRequests {
				want = "provider_rate_limit"
			}
			if err != nil || !failed || backend.cooldown < tc.minDelay || backend.cooldown > tc.maxDelay || backend.releases != 1 ||
				len(store.search.attempts) != 1 || store.search.attempts[0].Outcome != want {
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
	if err != nil || !failed || len(store.search.attempts) != 1 || store.search.attempts[0].Outcome != "provider_rate_limit" {
		t.Fatalf("err=%v failed=%t audit=%+v", err, failed, store.search.attempts)
	}
	for _, op := range []string{"cooldown", "release"} {
		if n := testutil.ToFloat64(tool.cleanupErrors.WithLabelValues("brave", op)); n != 1 {
			t.Errorf("%s errors=%v", op, n)
		}
	}
}

func TestWebSearchBindingChangedDuringAdmission(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*searchTestState)
	}{
		{"revoked", func(s *searchTestState) { s.missing = true }},
		{"rotated", func(s *searchTestState) { s.revision.Credential++ }},
		{"policy updated", func(s *searchTestState) { s.revision.Policy++ }},
	} {
		for wantSent, id := range []string{firstSearchID, secondSearchID} {
			t.Run(tc.name+"/"+id, func(t *testing.T) {
				sent := 0
				tool, store, resolver := searchFixture(t, true, func(*http.Request) (*http.Response, error) {
					sent++
					return searchReply(503, ""), nil
				})
				i := resolver[id]
				i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 3, 60
				resolver[id] = i
				backend := &changeSearchOnAdmit{
					searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend()},
					id:                      id, change: func() { tc.change(&store.search) },
				}
				tool.handler.Backend = backend
				msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
				if err != nil || !failed || sent != wantSent || !strings.Contains(msg, "check the integration") {
					t.Fatalf("failed=%v msg=%q err=%v dispatches=%d", failed, msg, err, sent)
				}
				attempts := store.search.attempts
				if len(attempts) != wantSent+1 || attempts[wantSent].Outcome != "configuration" || backend.releases != len(attempts) ||
					!slices.Equal(backend.outcomes, []CircuitBreakerOutcome{CircuitOutcomeNeutral}) {
					t.Fatalf("attempts=%+v releases=%d circuit=%v", attempts, backend.releases, backend.outcomes)
				}
			})
		}
	}
}

func TestWebSearchRetryGuidance(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		first, second string
		delay         int
	}{
		{"cooldown", http.StatusTooManyRequests, "provider_rate_limit", ReasonProviderCooldown, 60},
		{"circuit", http.StatusInternalServerError, "transient", ReasonCircuitOpen, 0},
		{"rate", http.StatusInternalServerError, "transient", ReasonRate, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := 0
			tool, store, resolver := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
				sent++
				resp := searchReply(tc.status, "private provider details")
				resp.Header.Set("Retry-After", "60")
				return resp, nil
			})
			i := resolver[firstSearchID]
			if tc.second == ReasonCircuitOpen {
				i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 1, 60
			}
			if tc.second == ReasonRate {
				i.Burst = 1
			}
			resolver[firstSearchID] = i
			now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			backend := NewMemoryBackend()
			backend.SetClock(func() time.Time { return now })
			tool.handler.Backend = backend
			check := func(reason string, delay int) {
				t.Helper()
				msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
				var reply struct {
					Reason string `json:"reason"`
					Delay  int    `json:"retry_after_seconds"`
				}
				a := store.search.attempts
				if err != nil || !failed || json.Unmarshal([]byte(msg), &reply) != nil || reply.Reason != reason || reply.Delay != delay ||
					strings.Contains(msg, "private") || sent != 1 || len(a) == 0 || a[len(a)-1].Outcome != reason {
					t.Fatalf("want %s delay %d; msg=%s err=%v sent=%d audit=%v", reason, delay, msg, err, sent, a)
				}
			}
			check(tc.first, tc.delay)
			if tc.second == ReasonRate {
				check(tc.second, 1)
				return
			}
			now = now.Add(5 * time.Second)
			check(tc.second, 55)
			check(ReasonDailyLimit, 12*60*60-5)
		})
	}
}
