package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGetPreviewStatusReturnsPreviewAndLatestDeployment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/pr-42-web":
			_ = json.NewEncoder(w).Encode(AppResponse{Slug: "pr-42-web", PreviewOfSlug: "web", PreviewPRNumber: 42})
		case "/v1/apps/pr-42-web/deployments/latest":
			_ = json.NewEncoder(w).Encode(DeploymentResponse{ID: "deploy-42", Status: "pending"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL, "token").GetPreviewStatus(context.Background(), "pr-42-web")
	if err != nil {
		t.Fatal(err)
	}
	if got.App.PreviewPRNumber != 42 || got.LatestDeployment == nil || got.LatestDeployment.ID != "deploy-42" {
		t.Fatalf("status = %+v", got)
	}
}

func TestGetPreviewStatusAllowsPreviewWithoutDeployment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/apps/pr-42-web" {
			_ = json.NewEncoder(w).Encode(AppResponse{Slug: "pr-42-web", PreviewOfSlug: "web"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"not_found","status":404}`))
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL, "token").GetPreviewStatus(context.Background(), "pr-42-web")
	if err != nil {
		t.Fatal(err)
	}
	if got.LatestDeployment != nil {
		t.Fatalf("latest deployment = %+v, want nil", got.LatestDeployment)
	}
}

func TestGetPreviewStatusRejectsProductionApp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(AppResponse{Slug: "web"})
	}))
	defer srv.Close()

	if _, err := NewClient(srv.URL, "token").GetPreviewStatus(context.Background(), "web"); err == nil {
		t.Fatal("GetPreviewStatus succeeded for a production app")
	}
}

// CI holding an app-bound deploy token or a preview-read bearer can read
// /v1/preview/{slug} but not /v1/apps (ADR-20261105090226).
func TestGetPreviewStatusReadsPreviewRouteFirst(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/preview/pr-42-web" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"forbidden","status":403}`))
			return
		}
		_ = json.NewEncoder(w).Encode(PreviewResourceResponse{
			App:              AppResponse{Slug: "pr-42-web", PreviewOfSlug: "web", PreviewPRNumber: 42},
			LatestDeployment: &DeploymentResponse{ID: "deploy-42", Status: "live"},
		})
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL, "token").GetPreviewStatus(context.Background(), "pr-42-web")
	if err != nil {
		t.Fatal(err)
	}
	if got.App.PreviewPRNumber != 42 || got.LatestDeployment == nil || got.LatestDeployment.ID != "deploy-42" {
		t.Fatalf("status = %+v", got)
	}
}

func TestGetPreviewStatusKeepsNonNotFoundPreviewRouteErrors(t *testing.T) {
	var appReads int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/preview/pr-42-web" {
			appReads++
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"forbidden","status":403}`))
	}))
	defer srv.Close()

	if _, err := NewClient(srv.URL, "token").GetPreviewStatus(context.Background(), "pr-42-web"); err == nil {
		t.Fatal("GetPreviewStatus succeeded on a 403")
	}
	if appReads != 0 {
		t.Fatalf("app route reads = %d, want none after a non-404 preview error", appReads)
	}
}

func TestGetPreviewReturnsFirstClassResource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/preview/pr-42-web" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(PreviewResourceResponse{
			App:     AppResponse{Slug: "pr-42-web", PreviewOfSlug: "web", PreviewPRNumber: 42},
			Changes: PreviewProductionChangesResponse{ArtifactChanged: true},
			Links:   PreviewResourceLinksResponse{URL: "https://pr-42-web.gregale.dev"},
		})
	}))
	defer srv.Close()

	got, err := NewClient(srv.URL, "token").GetPreview(context.Background(), "pr-42-web")
	if err != nil {
		t.Fatal(err)
	}
	if got.App.PreviewPRNumber != 42 || !got.Changes.ArtifactChanged || got.Links.URL == "" {
		t.Fatalf("preview = %+v", got)
	}
}

func TestGetPreviewEnvironmentStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/preview/pr-42-web/environment" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(PreviewEnvironmentStatusResponse{RootSlug: "pr-42-web", PRNumber: 42,
			CommitSHA: "abc1234", Phase: "building", TotalWorkloads: 2,
			Members: []PreviewEnvironmentMemberResponse{{Slug: "pr-42-web"}, {Slug: "pr-42-worker"}}})
	}))
	defer srv.Close()
	got, err := NewClient(srv.URL, "token").GetPreviewEnvironmentStatus(context.Background(), "pr-42-web")
	if err != nil || got.PRNumber != 42 || len(got.Members) != 2 {
		t.Fatalf("environment = (%+v, %v)", got, err)
	}
}

func TestVerifyPreviewAcceptsOnlyCanonicalReviewURLs(t *testing.T) {
	const slug = "pr-42-web"
	const deployment = "11111111-1111-4111-8111-111111111111"
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const otherHead = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const host = "console.gregale.test"
	for _, tc := range []struct {
		name, link string
		wantError  bool
	}{
		{"new deployment", PreviewDeploymentReviewURL(host, slug, deployment), false},
		{"reused deployment", PreviewVerificationReviewURL(host, slug, deployment, head), false},
		{"wrong head", PreviewVerificationReviewURL(host, slug, deployment, otherHead), true},
		{"unexpected query", PreviewVerificationReviewURL(host, slug, deployment, head) + "&extra=1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(PreviewVerificationResponse{
					RootSlug: slug, CommitSHA: head, DeploymentID: deployment, HTTPStatus: 200,
					Verified: true, CheckedAt: time.Now(), ReviewURL: tc.link,
				})
			}))
			defer srv.Close()
			got, err := NewClient(srv.URL, "token").VerifyPreview(t.Context(), slug, PreviewVerificationRequest{
				CommitSHA: head, Path: "/healthz", DeploymentID: deployment,
			})
			if (err != nil) != tc.wantError || (err == nil && (!got.Verified || got.ReviewURL != tc.link || got.ReviewOrigin() != "https://"+host)) {
				t.Fatalf("VerifyPreview = %+v, %v", got, err)
			}
		})
	}
}
