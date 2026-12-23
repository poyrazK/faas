package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type failingAppLookupStore struct{ MemStore *state.MemStore }

func (*failingAppLookupStore) AppByID(context.Context, string) (state.App, error) {
	return state.App{}, errors.New("database unavailable")
}

// A failed production lookup must not fail status or discovery, and must not
// fall back to offering a fresh stage for an app that may already have one.
func TestFirstGitRecoveryActionsWithholdProductionOnLookupFailure(t *testing.T) {
	s := newServerWithDeps(statetest.NewMem(&failingAppLookupStore{MemStore: state.NewMemStore()}), slog.New(slog.DiscardHandler), "gregale.dev",
		noopNotifier{}, "", noopMailer{}, nil, nil, nil, time.Minute, "")
	sha := strings.Repeat("c", 40)
	const dep = "4a4800c9-42e8-4050-a58a-98f5bf49ebaa"
	out := api.FirstGitPreview{
		OperationID: "operation", App: "service", PreviewApp: "preview", RepositoryURL: "https://github.com/acme/api", CommitSHA: sha,
		DeploymentID: dep, CheckPath: "/ready", Visibility: api.AppVisibilityInternal, Status: "verified", Verified: true,
		HeadStatus: "current", RepositoryPreviews: true,
		Proof: &api.PreviewVerificationResponse{Verified: true, RootSlug: "preview", CommitSHA: sha, DeploymentID: dep, CheckedPath: "/ready", CheckedAt: time.Now(), HTTPStatus: 200},
	}
	if _, ok := (api.FirstGitPreview{NextActions: firstGitActions(out)}).NextAction("review_production"); !ok {
		t.Fatal("fixture does not offer production by default")
	}
	s.firstGitRecoveryActions(httptest.NewRequest("GET", "/v1/first-git-previews", nil), state.Account{ID: "acct"}, firstGitPreviewPlan{Receipt: out}, &out)
	if _, ok := out.NextAction("review_production"); ok {
		t.Fatalf("lookup failure still offered a fresh production stage: %+v", out.NextActions)
	}
	for _, id := range []string{"resume_stage", "resume_activation"} {
		if _, ok := out.NextAction(id); ok {
			t.Fatalf("lookup failure offered %s", id)
		}
	}
}
