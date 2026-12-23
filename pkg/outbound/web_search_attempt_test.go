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
		{"seconds", 429, "60", 59 * time.Second, time.Minute, true},
		{"date", 503, "", 55 * time.Second, time.Minute, false},
		{"bounded", 429, "7200", maxProviderCooldown - time.Second, maxProviderCooldown, false},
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
				// Force the separate cooldown gate and ensure the binding is
				// checked before that gate can advance the stored revision.
				store.search.revision.Policy = 1
				for key, integration := range resolver {
					integration.PolicyRevision = 1
					resolver[key] = integration
				}
				i := resolver[id]
				i.CircuitBreakerFailureThreshold, i.CircuitBreakerOpenSeconds = 3, 60
				resolver[id] = i
				backend := &changeSearchOnAdmit{
					searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend()},
					id:                      id, change: func() { tc.change(&store.search) },
				}
				tool.handler.Backend = backend
				msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
				// A changed primary is a configuration error. A changed fallback
				// keeps the primary's transient retry guidance.
				want := "check the integration"
				if wantSent == 1 {
					want = `"fallback_reason":"configuration"`
				}
				if err != nil || !failed || sent != wantSent || !strings.Contains(msg, want) {
					t.Fatalf("failed=%v msg=%q err=%v dispatches=%d", failed, msg, err, sent)
				}
				if gate, err := backend.AllowProviderRequest(t.Context(), id, 0); err != nil || !gate.Allowed {
					t.Fatalf("stale dispatch changed the cooldown: %+v err=%v", gate, err)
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

func TestWebSearchLeaseAfterAdmission(t *testing.T) {
	for _, elapsed := range []time.Duration{750 * time.Millisecond, time.Second} {
		t.Run(elapsed.String(), func(t *testing.T) {
			sends := 0
			tool, store, _ := searchFixture(t, false, func(req *http.Request) (*http.Response, error) {
				sends++
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) > time.Second-elapsed {
					t.Errorf("dispatch restarted the lease: remaining=%v", time.Until(deadline))
				}
				return searchReply(200, `{"web":{"results":[]}}`), nil
			})
			now := time.Now()
			backend := &changeSearchOnAdmit{
				searchAccountingBackend: &searchAccountingBackend{MemoryBackend: NewMemoryBackend()},
				id:                      firstSearchID, change: func() { now = now.Add(elapsed) },
			}
			backend.SetClock(func() time.Time { return now })
			tool.handler.Backend = backend
			_, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`))
			want, calls := "ok", 1
			if elapsed >= time.Second {
				want, calls = "lease_expired", 0
			}
			a := store.search.attempts
			if err != nil || failed != (calls == 0) || sends != calls || backend.releases != 1 || len(a) != 1 || a[0].Outcome != want {
				t.Fatalf("failed=%v err=%v sent=%d releases=%d audit=%v", failed, err, sends, backend.releases, a)
			}
		})
	}
}

func testSearchStaleCooldown(t *testing.T, backend ProviderCooldownBackend, id string, current, stale int64) {
	t.Helper()
	ctx := t.Context()
	if err := backend.RecordProviderCooldown(ctx, id, current, time.Minute); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		d, err := backend.AllowProviderRequest(ctx, id, current)
		if err != nil || d.Allowed || d.RetryAfter < 50*time.Second {
			t.Fatalf("newer cooldown lost: %+v err=%v", d, err)
		}
	}
	if d, err := backend.AllowProviderRequest(ctx, id, stale); err == nil || d.Allowed {
		t.Fatalf("stale dispatch gate=%+v err=%v", d, err)
	}
	check()
	if err := backend.RecordProviderCooldown(ctx, id, stale, time.Second); err == nil {
		t.Error("accepted stale provider response")
	}
	check()
}

func TestWebSearchStaleCooldown(t *testing.T) {
	backend := NewMemoryBackend()
	s := AdmissionSpec{IntegrationID: firstSearchID, RatePerSecond: 10, Burst: 5, MaxInFlight: 1, LeaseTTL: time.Second}
	d, err := backend.Admit(t.Context(), s)
	if err != nil || !d.Granted {
		t.Fatal(d, err)
	}
	if err := backend.Release(t.Context(), s.IntegrationID, d.LeaseID); err != nil {
		t.Fatal(err)
	}
	testSearchStaleCooldown(t, backend, s.IntegrationID, 2, 1)
}

func TestWebSearchFallbackRetryGuidance(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		delay         int
	}{
		{"rejected", "rejected", 60},
		{"transport", "unavailable", 60},
		{"malformed", "invalid", 60},
		{"daily", ReasonDailyLimit, 60},
		{"cooldown", "provider_rate_limit", 60},
		{"fallback only", "provider_rate_limit", 0},
		{"success", "ok", 60},
		{"missing", "configuration", 60},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := 0
			tool, store, resolver := searchFixture(t, true, func(r *http.Request) (*http.Response, error) {
				sent++
				if r.URL.Host == "api.search.brave.com" {
					resp := searchReply(429, "")
					if tc.delay > 0 {
						resp.Header.Set("Retry-After", "60")
					}
					return resp, nil
				}
				switch tc.outcome {
				case "rejected":
					return searchReply(401, ""), nil
				case "unavailable":
					return nil, errors.New("private outage")
				case "invalid":
					return searchReply(200, "{}"), nil
				case "provider_rate_limit":
					resp := searchReply(429, "")
					resp.Header.Set("Retry-After", "3600")
					return resp, nil
				}
				return searchReply(200, `{"results":[]}`), nil
			})
			b := NewMemoryBackend()
			b.SetClock(func() time.Time { return time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC) })
			tool.handler.Backend = b
			wantSent, wantAttempts := 2, 2
			switch tc.name {
			case "daily":
				wantSent = 1
				for range 2 {
					d, e := b.Admit(t.Context(), AdmissionSpec{IntegrationID: secondSearchID, RatePerSecond: 10, Burst: 5, MaxInFlight: 1, LeaseTTL: time.Second})
					if e != nil || !d.Granted {
						t.Fatal(d, e)
					}
					if e = b.Release(t.Context(), secondSearchID, d.LeaseID); e != nil {
						t.Fatal(e)
					}
				}
			case "missing":
				delete(resolver, secondSearchID)
				wantSent, wantAttempts = 1, 1
			}
			msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"weather"}`))
			a := store.search.attempts
			if err != nil || failed != (tc.outcome != "ok") || sent != wantSent || len(a) != wantAttempts || a[0].Outcome != "provider_rate_limit" || (wantAttempts == 2 && a[1].Outcome != tc.outcome) {
				t.Fatalf("msg=%s err=%v failed=%t sent=%d audit=%v", msg, err, failed, sent, a)
			}
			var reply struct {
				Reason   string `json:"reason"`
				Fallback string `json:"fallback_reason"`
				Delay    int    `json:"retry_after_seconds"`
			}
			if json.Unmarshal([]byte(msg), &reply) != nil || strings.Contains(msg, "private") || (failed && (reply.Reason != "provider_rate_limit" || reply.Delay != tc.delay || reply.Fallback != tc.outcome)) || (!failed && reply.Delay != 0) {
				t.Fatalf("incorrect retry guidance: %s", msg)
			}
		})
	}
}

func TestWebSearchRetryExpiresWhileFallbackRuns(t *testing.T) {
	tool, store, resolver := searchFixture(t, true, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.search.brave.com" {
			resp := searchReply(http.StatusTooManyRequests, "")
			resp.Header.Set("Retry-After", "1")
			return resp, nil
		}
		time.Sleep(1050 * time.Millisecond)
		return searchReply(http.StatusServiceUnavailable, ""), nil
	})
	i := resolver[secondSearchID]
	i.RequestTimeout = 3 * time.Second
	resolver[secondSearchID] = i
	msg, failed, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"weather"}`))
	var reply map[string]any
	if err != nil || !failed || json.Unmarshal([]byte(msg), &reply) != nil || reply["reason"] != "provider_rate_limit" || reply["fallback_reason"] != "transient" || reply["retry_after_seconds"] != nil || len(store.search.attempts) != 2 {
		t.Fatalf("expired retry hint: %s err=%v attempts=%v", msg, err, store.search.attempts)
	}
}

type captureSearchAdmit struct {
	*MemoryBackend
	specs []AdmissionSpec
}

func (b *captureSearchAdmit) Admit(ctx context.Context, spec AdmissionSpec) (Decision, error) {
	b.specs = append(b.specs, spec)
	return b.MemoryBackend.Admit(ctx, spec)
}

// Admission resets the shared retry budget when the spec's value differs from
// the stored one, so search must send the integration's own budget.
func TestWebSearchAdmissionKeepsRetryBudget(t *testing.T) {
	tool, _, resolver := searchFixture(t, false, func(*http.Request) (*http.Response, error) {
		return searchReply(200, `{"web":{"results":[]}}`), nil
	})
	i := resolver[firstSearchID]
	i.RetryBudgetPerMinute = 10
	resolver[firstSearchID] = i
	backend := &captureSearchAdmit{MemoryBackend: NewMemoryBackend()}
	tool.handler.Backend = backend
	if _, _, err := tool.Call(t.Context(), capabilityTestRun, []byte(`{"query":"test"}`)); err != nil {
		t.Fatal(err)
	}
	if len(backend.specs) == 0 || backend.specs[0].RetryBudgetPerMinute != 10 {
		t.Fatalf("admission specs = %+v; want RetryBudgetPerMinute 10", backend.specs)
	}
}
