package api

import (
	"strings"
	"testing"
)

func TestPreviewURLInspectionTarget(t *testing.T) {
	for raw, want := range map[string]string{
		"https://pr-42-shop.gregale.dev":                      "/",
		"https://pr-42-shop.gregale.dev?full=true":            "/?full=true",
		"https://pr-42-shop.gregale.dev/ready%2Fapi?copy=%2B": "/ready%2Fapi?copy=%2B",
	} {
		host, path, err := (PreviewURLInspection{URL: raw}).Target()
		if err != nil || host != "pr-42-shop.gregale.dev" || path != want {
			t.Fatalf("%q yielded host %q, path %q, error %v", raw, host, path, err)
		}
	}
	for _, raw := range []string{
		"http://pr-42-shop.gregale.dev/ready",
		"https://pr-42-shop.gregale.dev:443/ready",
		"https://pr-42-shop.gregale.dev/ready#",
		"https://name@pr-42-shop.gregale.dev/ready",
		"//pr-42-shop.gregale.dev/ready",
		"https://pr-42-shop.gregale.dev//ready",
	} {
		if _, _, err := (PreviewURLInspection{URL: raw}).Target(); err == nil {
			t.Errorf("accepted invalid preview URL %q", raw)
		}
	}
}

func TestPreviewDashboardInspectionTarget(t *testing.T) {
	const id = "81fa5cc1-2b64-44aa-a257-9050aa9928d4"
	const prefix = "https://gregale.dev/dashboard"
	const path = "/catalog?detail=1"
	for raw, wantSlug := range map[string]string{
		prefix + "/apps/pr-42-shop/deployments/" + id + "#preview-response": "pr-42-shop",
		prefix + "/releases/" + id: "",
	} {
		input := PreviewURLInspection{URL: raw, Path: path}
		host, got, err := input.Target()
		slug, deployment, parseErr := input.DashboardDeployment()
		if err != nil || parseErr != nil || host != "gregale.dev" || got != path || slug != wantSlug || deployment != id {
			t.Fatalf("%q yielded %q %q %q %q (%v, %v)", raw, host, got, slug, deployment, err, parseErr)
		}
	}
	head := strings.Repeat("a", 40)
	pinned := PreviewURLInspection{URL: PreviewVerificationReviewURL("gregale.dev", "pr-42-shop", id, head), Path: path}
	if _, _, err := pinned.Target(); err != nil || pinned.DashboardPreviewHead() != head {
		t.Fatalf("verified dashboard link did not preserve its head: %v", err)
	}
	for _, input := range []PreviewURLInspection{
		{URL: "https://pr-42-shop.gregale.dev/catalog", Path: path},
		{URL: prefix + "/apps/shop/deployments/" + id, Path: path},
		{URL: prefix + "/releases/latest", Path: path},
		{URL: prefix + "/releases/" + id + "?other=deploy", Path: path},
		{URL: prefix + "/releases/" + id + "#preview-response", Path: path},
		{URL: prefix + "/apps/pr-42-shop/deployments/" + id + "#redirect", Path: path},
		{URL: prefix + "/releases/" + id, Path: "//other.example/catalog"},
		{URL: prefix + "/releases/" + id, Path: "/catalog", Method: "POST"},
	} {
		if _, _, err := input.Target(); err == nil {
			t.Fatalf("accepted invalid dashboard inspection: %+v", input)
		}
	}
}
