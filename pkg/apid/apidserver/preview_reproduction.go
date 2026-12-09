package apidserver

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func previewReproduction(environment state.PRPreviewEnvironment, response api.PreviewEnvironmentStatusResponse) *api.PreviewReproductionPlan {
	set := environment.Set
	if set.Closed || set.BranchFallback != "" || len(environment.Members) != 1 {
		return nil
	}
	member := environment.Members[0]
	if member.AppID != set.RootAppID || member.PreviewState != state.PreviewPrStateOpen || set.MemberCommit(member.AppID) != set.CommitSHA {
		return nil
	}
	root := environment.RootSourceDir
	if root == "" {
		root = "."
	}
	plan := api.PreviewReproductionPlan{
		PreviewSlug: member.Slug, ParentApp: member.PreviewOfSlug, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: set.CommitSHA, SourceRoot: root, DeploymentID: member.DeploymentID,
		RequiredKeys: []string{}, PostgresKeys: []string{},
	}
	report := set.Configuration.Report
	if report.CommitSHA == set.CommitSHA && report.Scope == api.PreviewEnvScope {
		plan.RequirementsKnown = true
		for _, check := range report.Checks {
			switch check.Kind {
			case "secret_declaration", "postgres_declaration":
				plan.RequirementsKnown = false
			case "sealed_secret", "managed_postgres":
				if api.ValidateSecretKey(check.Key) == nil {
					plan.RequiredKeys = append(plan.RequiredKeys, check.Key)
					if check.Kind == "managed_postgres" {
						plan.PostgresKeys = append(plan.PostgresKeys, check.Key)
					}
				}
			}
		}
	}
	slices.Sort(plan.RequiredKeys)
	slices.Sort(plan.PostgresKeys)
	plan.RequiredKeys = slices.Compact(plan.RequiredKeys)
	plan.PostgresKeys = slices.Compact(plan.PostgresKeys)
	response.Reproduction = &plan
	return response.LocalReproduction()
}
