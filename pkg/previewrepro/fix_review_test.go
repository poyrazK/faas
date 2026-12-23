package previewrepro

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

func TestParseFixReviewLink(t *testing.T) {
	const host, base, slug = "gregale.dev", "https://api.gregale.dev", "pr-42-shop-api"
	failed, fix, sha := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("a", 40)
	failure := api.PreviewDeploymentReviewURL(host, slug, failed)
	diagnostics := api.PreviewFailureDiagnosticsURL(host, slug, failed)
	comparison := apihostingreceipt.PreviewFixReviewURL(host, slug, failed, fix)
	for _, tc := range []struct {
		name, link, commit, wantFix string
	}{
		{"failed deployment", failure, sha, ""},
		{"failed request diagnostics", diagnostics, sha, ""},
		{"exact comparison", comparison, "", fix},
		{"exact comparison with commit assertion", comparison, sha, fix},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseFixReviewLink(tc.link, base, tc.commit)
			want := FixReviewTarget{Preview: slug, ParentApp: "shop-api", Request: apihostingreceipt.PreviewFixRequest{
				FailedDeploymentID: failed, FixDeploymentID: tc.wantFix, FixCommitSHA: tc.commit,
			}}
			if err != nil || got != want {
				t.Fatalf("target = %+v, %v, want %+v", got, err, want)
			}
		})
	}
	for _, tc := range []struct{ name, link, commit string }{
		{"wrong host", strings.Replace(comparison, host, "example.org", 1), ""},
		{"credentials", strings.Replace(comparison, "https://", "https://someone@", 1), ""},
		{"no host", strings.Replace(comparison, host, "", 1), ""},
		{"encoded path", strings.Replace(comparison, "/apps/", "/%61pps/", 1), ""},
		{"extra query", comparison + "&unexpected=1", ""},
		{"duplicate failed deployment", comparison + "&failed_deployment=" + failed, ""},
		{"same deployment", strings.Replace(comparison, "failed_deployment="+failed, "failed_deployment="+fix, 1), ""},
		{"failed deployment without commit", failure, ""},
		{"comparison with short commit", comparison, sha[:7]},
		{"bad PR number", strings.Replace(comparison, "pr-42-", "pr-0-", 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseFixReviewLink(tc.link, base, tc.commit); err == nil {
				t.Fatal("invalid review link was accepted")
			}
		})
	}
}

func TestParseDeploymentReviewLink(t *testing.T) {
	const host, base, slug = "gregale.dev", "https://api.gregale.dev", "pr-42-shop-api"
	failed, fix := strings.Repeat("1", 32), strings.Repeat("2", 32)
	failure := api.PreviewDeploymentReviewURL(host, slug, failed)
	diagnostics := api.PreviewFailureDiagnosticsURL(host, slug, failed)
	for _, link := range []string{failure, diagnostics} {
		gotSlug, gotID, err := ParseDeploymentReviewLink(link, base)
		if err != nil || gotSlug != slug || gotID != failed {
			t.Fatalf("selector = %s %s %v", gotSlug, gotID, err)
		}
	}
	for _, link := range []string{
		apihostingreceipt.PreviewFixReviewURL(host, slug, failed, fix),
		strings.Replace(failure, host, "elsewhere.example", 1),
		strings.Replace(failure, "#preview-response", "/#preview-response", 1),
		strings.Replace(diagnostics, "diagnose_preview=1", "diagnose_preview=2", 1),
	} {
		if _, _, err := ParseDeploymentReviewLink(link, base); err == nil {
			t.Errorf("accepted unsupported link %s", link)
		}
	}
}

// A local API (tests, `gregale dev`) hands out the same API-origin links as
// production, so its own diagnostics link must parse on that connection.
func TestParseFixReviewLinkLoopbackAPIOrigin(t *testing.T) {
	const slug = "pr-42-shop-api"
	failed, sha := strings.Repeat("1", 32), strings.Repeat("a", 40)
	for _, host := range []string{"gregale.dev", "api.gregale.dev"} {
		for _, base := range []string{"http://127.0.0.1:4321", "http://localhost:8080"} {
			link := api.PreviewFailureDiagnosticsURL(host, slug, failed)
			if got, err := ParseFixReviewLink(link, base, sha); err != nil || got.Request.FailedDeploymentID != failed {
				t.Fatalf("%s on %s: %+v, %v", link, base, got, err)
			}
		}
	}
	if _, err := ParseFixReviewLink(api.PreviewFailureDiagnosticsURL("api.example.org", slug, failed), "http://127.0.0.1:4321", sha); err == nil {
		t.Fatal("a foreign API origin was accepted on a local connection")
	}
}
