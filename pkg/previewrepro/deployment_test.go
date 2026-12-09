package previewrepro

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestForDeploymentPinsRepositoryAndWorkload(t *testing.T) {
	preview := api.AppResponse{ID: "preview-id", Slug: "pr-42-shop", PreviewOfSlug: "shop", PreviewPRNumber: 42}
	d := api.DeploymentResponse{ID: strings.Repeat("1", 32), AppID: preview.ID,
		Kind: "preview", PRNumber: 42, Scope: "default", CommitSHA: strings.Repeat("a", 40),
		SourceRoot: "services/old-api"}
	d.SourceURL = "https://codeload.github.com/octo/shop/tar.gz/" + d.CommitSHA
	p, err := ForDeployment(preview, "octo/shop", d)
	if err != nil || p.CommitSHA != d.CommitSHA || p.DeploymentID != d.ID || p.SourceRoot != d.SourceRoot ||
		p.Command != "gregale dev --local --from-preview pr-42-shop --deployment "+d.ID ||
		p.RequirementsKnown || p.CheckCommand != "" {
		t.Fatalf("deployment plan = %+v (%v)", p, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*api.DeploymentResponse)
	}{
		{"different app", func(d *api.DeploymentResponse) { d.AppID = "other" }},
		{"different PR", func(d *api.DeploymentResponse) { d.PRNumber = 43 }},
		{"unpinned source", func(d *api.DeploymentResponse) { d.SourceURL = "github://octo/shop@main" }},
		{"different repository", func(d *api.DeploymentResponse) { d.SourceURL = "github://octo/other@" + d.CommitSHA }},
		{"outside checkout", func(d *api.DeploymentResponse) { d.SourceRoot = "../other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := d
			tc.change(&changed)
			if plan, err := ForDeployment(preview, "octo/shop", changed); err == nil || plan != nil {
				t.Fatalf("accepted invalid deployment: %+v (%v)", plan, err)
			}
		})
	}
}
