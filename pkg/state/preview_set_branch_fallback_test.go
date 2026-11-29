package state_test

// adr: 20261113121342 amendment 2026-11-29 — a PR preview set records why a
// pull request of a project on branch previews got an app preview, and a new
// head replaces it.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type branchFallbackSetStore interface {
	state.PRPreviewSetBatchStore
	state.PRPreviewSetStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateProject(context.Context, state.Project) (state.Project, error)
	CreateApp(context.Context, state.App) (state.App, error)
}

func checkPRPreviewSetBranchFallback(t *testing.T, ctx context.Context, store branchFallbackSetStore, prefix string) {
	t.Helper()
	account, err := store.CreateAccount(ctx, prefix+"-fallback@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: prefix + "-fallback"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID,
		Slug: prefix + "-web", WorkloadName: prefix + "-web", RAMMB: 128, Status: state.AppActive}); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour)
	preview := state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "pr-3-" + prefix + "-web",
		WorkloadName: prefix + "-web", PreviewOfSlug: prefix + "-web", PreviewPrNumber: 3,
		PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expiry, RAMMB: 128, Status: state.AppActive}
	limits := api.Limits{DeployedApps: 5, PreviewApps: 5}
	reason := "The pull request's environment branch could not be made (environment pr-3 already exists or is reserved), so it gets an app preview."
	head := state.PRPreviewHead{InstallationID: 9, RepoFullName: "octo/" + prefix, PRNumber: 3, CommitSHA: strings.Repeat("a", 40), BranchFallback: reason}
	if _, err := store.ReservePRPreviewSet(ctx, head, []state.App{preview}, limits); err != nil {
		t.Fatal(err)
	}
	set, err := store.GetPRPreviewSet(ctx, 9, "octo/"+prefix, 3)
	if err != nil || set.BranchFallback != reason {
		t.Fatalf("set after a fallback head = %+v, %v; want its reason", set, err)
	}
	head.CommitSHA, head.BranchFallback = strings.Repeat("b", 40), ""
	if _, err := store.ReservePRPreviewSet(ctx, head, []state.App{preview}, limits); err != nil {
		t.Fatal(err)
	}
	if set, err := store.GetPRPreviewSet(ctx, 9, "octo/"+prefix, 3); err != nil || set.BranchFallback != "" {
		t.Fatalf("set after a head without a fallback = %+v, %v; want no reason", set, err)
	}
}

func TestMemPRPreviewSetBranchFallback(t *testing.T) {
	checkPRPreviewSetBranchFallback(t, context.Background(), state.NewMemStore(), "mem")
}

func TestPgPRPreviewSetBranchFallback(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	checkPRPreviewSetBranchFallback(t, ctx, store, "pg")
}
