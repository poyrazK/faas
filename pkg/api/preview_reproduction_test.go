package api

import (
	"strings"
	"testing"
)

func TestPreviewReproductionPlanMatchesRecordedHead(t *testing.T) {
	const slug = "pr-42-shop-api"
	const release = "12345678-0000-4000-8000-abcdef123456"
	head := strings.Repeat("a", 40)
	plan := PreviewReproductionPlan{PreviewSlug: slug, ParentApp: "shop-api", PRNumber: 42, RepoFullName: "octo/shop",
		CommitSHA: head, SourceRoot: "services/api", DeploymentID: release,
		RequiredKeys: []string{"DATABASE_URL"}, PostgresKeys: []string{"DATABASE_URL"}}
	status := PreviewEnvironmentStatusResponse{RootSlug: slug, PRNumber: 42, RepoFullName: "octo/shop",
		CommitSHA: head, Members: []PreviewEnvironmentMemberResponse{{Slug: slug, DeploymentID: release}}}
	for _, test := range []struct {
		name   string
		change func(*PreviewReproductionPlan, *PreviewEnvironmentStatusResponse)
	}{
		{name: "matches"},
		{name: "stale head", change: func(p *PreviewReproductionPlan, _ *PreviewEnvironmentStatusResponse) {
			p.CommitSHA = strings.Repeat("b", 40)
		}},
		{name: "stale deployment", change: func(p *PreviewReproductionPlan, _ *PreviewEnvironmentStatusResponse) { p.DeploymentID = "" }},
		{name: "wrong repository", change: func(p *PreviewReproductionPlan, _ *PreviewEnvironmentStatusResponse) { p.RepoFullName = "other/shop" }},
		{name: "unsafe source", change: func(p *PreviewReproductionPlan, _ *PreviewEnvironmentStatusResponse) { p.SourceRoot = "../other" }},
		{name: "closed preview", change: func(_ *PreviewReproductionPlan, s *PreviewEnvironmentStatusResponse) { s.Phase = "closed" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate, current := plan, status
			current.Reproduction = &candidate
			if test.change != nil {
				test.change(&candidate, &current)
				if current.LocalReproduction() != nil {
					t.Fatal("invalid reproduction plan was accepted")
				}
				return
			}
			got := current.LocalReproduction()
			if got == nil || got.Command != "gregale dev --local --from-preview "+slug+" --head "+head+" --offline --postgres" {
				t.Fatalf("reproduction plan = %+v", got)
			}
		})
	}
}
