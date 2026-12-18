//go:build !no_pg

package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPRPreviewReviewLinkLifecycle(t *testing.T) {
	ctx := t.Context()
	store := state.NewPgStore(pgtest.OpenMigrated(t))
	owner, err := store.CreateAccount(ctx, "preview-review-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-review-api", Type: state.AppTypeApp,
		RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive, PreviewOfSlug: "review-api",
		PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview,
		PRNumber: 42, CommitSHA: strings.Repeat("a", 40)})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	link := state.PreviewReviewLink{AppID: app.ID, DeploymentID: dep.ID, Path: "/healthz",
		TokenDigest: strings.Repeat("a", 64), ExpiresAt: now.Add(time.Minute)}
	if err := store.PutPreviewReviewLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	if got, err := store.ActivePreviewReviewLink(ctx, link.TokenDigest, now); err != nil || got.DeploymentID != dep.ID || got.Path != link.Path {
		t.Fatalf("review link = %+v, %v", got, err)
	}
	if _, err := store.ActivePreviewReviewLink(ctx, link.TokenDigest, link.ExpiresAt); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("expired review link = %v", err)
	}
	previous := link.TokenDigest
	link.TokenDigest = strings.Repeat("b", 64)
	if err := store.PutPreviewReviewLink(ctx, link); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivePreviewReviewLink(ctx, previous, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rotated token = %v", err)
	}
	if err := store.RevokePreviewReviewLink(ctx, app.ID, dep.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivePreviewReviewLink(ctx, link.TokenDigest, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("revoked review link = %v", err)
	}
	if got, err := store.PreviewReviewLinkByDeployment(ctx, app.ID, dep.ID); err != nil || got.RevokedAt == nil || got.Path != link.Path {
		t.Fatalf("deployment review approval = %+v, %v", got, err)
	}
}
