// adr: 20261218233807 amendment 11
package githubd

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

type contextCheckStore struct {
	d             agentcontexts.CheckDelivery
	saves, delays int
}

func (s *contextCheckStore) ClaimCheckDelivery(context.Context) (agentcontexts.CheckDelivery, error) {
	s.d.Attempts++
	return s.d, nil
}

func (s *contextCheckStore) SaveCheckDelivery(_ context.Context, d agentcontexts.CheckDelivery) error {
	s.saves++
	s.d.CheckRunID, s.d.Attempts = d.CheckRunID, 0
	return nil
}

func (s *contextCheckStore) DelayCheckDelivery(context.Context, agentcontexts.CheckDelivery, time.Duration) error {
	s.delays++
	return nil
}

func TestDeliverAgentContextCheck(t *testing.T) {
	store := &contextCheckStore{d: agentcontexts.CheckDelivery{InstallationID: 7, Check: api.AgentContextCheck{ID: "c-1", Package: "shop",
		Repository: "acme/shop", Commit: strings.Repeat("a", 40), State: api.AgentContextCheckRunning, Title: "Running", Summary: "text"}}}
	github := &fakeGitHubChecks{}
	server := httptest.NewServer(github)
	defer server.Close()
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "token", time.Now().Add(time.Hour), nil
	}), time.Minute)
	checks := &ChecksAPI{Tokens: tokens, HTTP: &singleHostClient{base: server.Client(), api: server.URL}, AppID: 9}
	deliver := func() {
		t.Helper()
		if err := DeliverAgentContextCheck(t.Context(), store, checks, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
			t.Fatal(err)
		}
	}
	// GitHub makes the check, but its answer is lost: the next delivery
	// finds it instead of making a second one.
	github.loseAnswer = true
	deliver()
	if store.delays != 1 || store.saves != 0 {
		t.Fatalf("lost answer: %+v", store)
	}
	deliver()
	if github.creates != 1 || github.last() != "in_progress/" || store.d.CheckRunID != 1 || github.runs[0]["name"] != "Gregale / context shop" {
		t.Fatalf("running: %+v, %+v", github, store)
	}
	store.d.Check.State, store.d.Check.Conclusion = api.AgentContextCheckDone, api.AgentContextCheckFailure
	deliver()
	if github.creates != 1 || github.last() != "completed/failure" {
		t.Fatalf("done: %+v", github)
	}
	// A refusal is tried a bounded number of times.
	github.status, store.saves = http.StatusForbidden, 0
	for i := 0; i < 50 && store.saves == 0; i++ {
		deliver()
	}
	if store.saves != 1 {
		t.Fatal("a refused check is sent for ever")
	}
}
