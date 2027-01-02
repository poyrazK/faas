package apidserver_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20270101170000
func TestPreviewCommentsAPI(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanFree)
	store := *e.Store()
	account := (*e.Acct()).ID
	app, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	const links, comments = "/v1/apps/shop/preview-comment-links", "/v1/apps/shop/preview-comments"
	ask := api.CreatePreviewCommentLinkRequest{PullRequest: 42}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPost, links, api.CreatePreviewCommentLinkRequest{}, nil), http.StatusBadRequest, api.CodeValidation)
	apidserver.AssertProblem(t, e.Do(t, http.MethodPost, links, ask, nil), http.StatusConflict, api.CodePreviewNotServing)

	ends := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	preview, err := store.CreateApp(ctx, state.App{AccountID: account, Slug: "pr-42-shop", PreviewOfSlug: "shop", PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &ends, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview, CommitSHA: strings.Repeat("a", 40), Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	gate := state.PreviewCommentStore(store)
	open := func(path string) (api.PreviewCommentLink, state.PreviewCommentLink) {
		t.Helper()
		var out api.PreviewCommentLink
		if rec := guardDo(t, e, http.MethodPost, path, ask, &out); rec.Code != http.StatusCreated || out.DeploymentID != d.ID || !out.ExpiresAt.Equal(ends) {
			t.Fatalf("link = %d %+v; want the release, until the preview ends", rec.Code, out)
		}
		u, err := url.Parse(out.URL)
		if err != nil || u.Scheme != "https" || u.Path != previewaccess.CommentsPath || !strings.Contains(u.Host, preview.Slug) {
			t.Fatalf("address = %s, %v", out.URL, err)
		}
		held, err := gate.AuthorizePreviewCommentLink(ctx, preview.ID, d.ID, previewaccess.TokenDigest(u.Fragment), time.Now())
		if err != nil {
			t.Fatalf("the link does not work: %v", err)
		}
		return out, held
	}
	mine, held := open(links)
	if mine.External || mine.Author == "" || strings.Contains(mine.Author, "@") || held.AppID != app.ID {
		t.Fatalf("own link = %+v", mine)
	}
	if shared, _ := open(links + "/external"); !shared.External || shared.Author != "" {
		t.Fatalf("external link = %+v", shared)
	}

	c, err := gate.CreatePreviewComment(ctx, held, state.PreviewCommentPlace{Page: "/cart", X: 1250, ViewportWidth: 1280}, "ada", "Too red", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var list api.PreviewCommentList
	if rec := guardDo(t, e, http.MethodGet, comments+"?pull_request=42&state=open", nil, &list); rec.Code != http.StatusOK || len(list.Comments) != 1 || list.Comments[0].XPercent != 12.5 {
		t.Fatalf("list = %d %+v", rec.Code, list)
	}
	for _, q := range []string{"?pull_request=x", "?state=closed"} {
		apidserver.AssertProblem(t, e.Do(t, http.MethodGet, comments+q, nil, nil), http.StatusBadRequest, api.CodeValidation)
	}
	var got api.PreviewComment
	for _, want := range []string{api.PreviewCommentResolved, api.PreviewCommentResolved, api.PreviewCommentOpen} {
		if rec := guardDo(t, e, http.MethodPatch, comments+"/"+c.ID, api.UpdatePreviewCommentRequest{State: want}, &got); rec.Code != http.StatusOK || got.State != want {
			t.Fatalf("%s = %d %+v", want, rec.Code, got)
		}
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPatch, comments+"/"+c.ID, api.UpdatePreviewCommentRequest{State: "done"}, nil), http.StatusBadRequest, api.CodeValidation)
	apidserver.AssertProblem(t, e.Do(t, http.MethodPatch, comments+"/"+uuid.NewString(), api.UpdatePreviewCommentRequest{State: api.PreviewCommentOpen}, nil), http.StatusNotFound, api.CodeNotFound)
	var revoked api.PreviewCommentLinksRevoked
	if rec := guardDo(t, e, http.MethodDelete, links+"?pull_request=42", nil, &revoked); rec.Code != http.StatusOK || revoked.Revoked != 2 {
		t.Fatalf("revoke = %d %+v", rec.Code, revoked)
	}
}

func TestPreviewCommentsRefuseAPrivatePreview(t *testing.T) {
	ctx := context.Background()
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	if _, err := store.CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "shop"}); err != nil {
		t.Fatal(err)
	}
	preview, err := store.CreateApp(ctx, state.App{AccountID: (*e.Acct()).ID, Slug: "pr-42-shop", PreviewOfSlug: "shop", PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, PlatformTenantRequired: true, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: preview.ID, Kind: state.DeploymentKindPreview, Status: state.DeployLive}); err != nil {
		t.Fatal(err)
	}
	apidserver.AssertProblem(t, e.Do(t, http.MethodPost, "/v1/apps/shop/preview-comment-links", api.CreatePreviewCommentLinkRequest{PullRequest: 42}, nil),
		http.StatusConflict, api.CodePreviewCommentsClosed)
}
