package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (s *definitionFixture) SandboxJobDefinitionHistory(_ context.Context, owner, name string, opts api.SandboxJobDefinitionHistoryOptions) (api.SandboxJobDefinitionHistory, error) {
	if owner != account || name != s.historyPage.Name {
		return api.SandboxJobDefinitionHistory{}, agentstore.ErrNotFound
	}
	s.historyOptions = opts
	return s.historyPage, nil
}

func TestSandboxJobDefinitionHistory(t *testing.T) {
	f, s := newRevisionHistory(t)
	s.historyPage = api.SandboxJobDefinitionHistory{Name: "ci", NextBeforeRevision: 2, Items: []api.SandboxJobDefinitionPublication{
		{Revision: 2, PreviousActiveRevision: 1, Method: "save", PublishedBy: "account:" + account},
	}}
	opts := api.SandboxJobDefinitionHistoryOptions{BeforeRevision: 3, Limit: 1}
	audits := slices.Clone(f.audits)
	got, err := f.client.GetSandboxJobDefinitionHistoryWithOptions(t.Context(), "ci", opts)
	if err != nil || got.Name != "ci" || got.NextBeforeRevision != 2 || len(got.Items) != 1 || got.Items[0].PublishedBy != "account:"+account || s.historyOptions != opts {
		t.Fatalf("page %+v opts %+v %v", got, s.historyOptions, err)
	}
	_, err = f.client.GetSandboxJobDefinitionHistory(t.Context(), "missing")
	var remote *api.APIError
	if !errors.As(err, &remote) || remote.Problem.Status != 404 || remote.Problem.Code != api.CodeSandboxJobDefinitionNotFound {
		t.Fatalf("missing name %v", err)
	}
	for _, q := range []string{"limit=0", "limit=51", "limit=1&limit=2", "before_revision=0", "before_revision=257", "before_revision=one", "before_revision=1&before_revision=1", "revision=1", "name=other", "limit=%zz"} {
		r := httptest.NewRequest(http.MethodGet, "/history?"+q, nil)
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.JobDefinitionHistory(w, r, pro())
		if w.Code != 400 {
			t.Fatalf("%s returned %d %s", q, w.Code, w.Body)
		}
	}
	if s.historyOptions != opts || len(s.reads) != 0 || len(f.store.sessions) != 0 || !slices.Equal(audits, f.audits) {
		t.Fatal("history request reached live job data or mutated state")
	}
}

func TestSandboxJobDefinitionPublicationEvidence(t *testing.T) {
	for _, mode := range []string{"strict", "matched"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			f, s := newRevisionHistory(t)
			if _, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{"trial"}}); err != nil {
				t.Fatal(err)
			}
			s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("baseline", 10000, 0)}
			if mode == "matched" {
				s.history[2] = append(s.history[2], revisionRun("surplus", 20000, 0))
			}
			s.history[3] = []agentstore.SandboxJobReliabilityRun{revisionRun("draft", 10000, 0)}
			one, zero := 1, 0
			req := api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, ComparisonMode: mode, MinRuns: &one, MaxRuntimeGrowthPercent: &zero}
			if _, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req); err != nil {
				t.Fatal(err)
			}
			g := s.promotionGate
			want := []api.SandboxJobGatePair{{CurrentJobID: "draft", BaselineJobID: "baseline"}}
			if g == nil || g.ComparisonMode != mode || g.Matching == nil || !slices.Equal(g.Matching.Pairs, want) || !slices.Equal(s.reads, []int{3, 2}) {
				t.Fatalf("promotion evidence %+v, reads %v", g, s.reads)
			}
		})
	}
}
