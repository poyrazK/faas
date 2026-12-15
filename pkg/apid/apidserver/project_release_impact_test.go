package apidserver

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseImpactPostgresSwitches(t *testing.T) {
	from := state.ReleasePostgresBindings{
		"DB_MAIN": {DatabaseID: "old", BindingID: "old-binding"},
		"DB_KEEP": {DatabaseID: "keep", BindingID: "keep-binding", CredentialGeneration: 1},
	}
	to := state.ReleasePostgresBindings{
		"DB_MAIN":  {DatabaseID: "new", BindingID: "new-binding"},
		"DB_KEEP":  {DatabaseID: "keep", BindingID: "keep-binding", CredentialGeneration: 2},
		"DB_ADDED": {DatabaseID: "added"},
	}
	comparison := releasediff.ComparePostgresInputs(
		&state.DeploymentRuntimeConfig{Postgres: from}, &state.DeploymentRuntimeConfig{Postgres: to}, nil, to,
	)
	out := api.ProjectReleaseImpactWorkload{}
	if got := addProjectPostgresSwitches("runtime", comparison.Runtime, &out); got != api.ProjectReleaseImpactComplete ||
		len(out.PostgresSwitches) != 1 || out.PostgresSwitches[0].Key != "DB_MAIN" ||
		out.PostgresSwitches[0].From.DatabaseID != "old" || out.PostgresSwitches[0].To.DatabaseID != "new" {
		t.Fatalf("runtime impact = %s, %+v", got, out.PostgresSwitches)
	}
	if got := addProjectPostgresSwitches("migration", comparison.Migration, &out); got != api.ProjectReleaseImpactPartial ||
		len(out.PostgresSwitches) != 1 {
		t.Fatalf("migration impact with missing baseline = %s, %+v", got, out.PostgresSwitches)
	}
	out.Coverage = api.ProjectReleaseImpactCoverage{
		APIContract: api.ProjectReleaseImpactComplete, RuntimePostgres: api.ProjectReleaseImpactComplete,
		MigrationPostgres: api.ProjectReleaseImpactPartial, ReleaseTask: api.ProjectReleaseImpactComplete,
	}
	out.ReleaseTaskStatus = api.ReleaseDiffRunFailed
	impact := projectReleaseImpactSummary(api.ProjectActivationMembershipComplete, []api.ProjectReleaseImpactWorkload{out})
	if impact.Coverage != api.ProjectReleaseImpactPartial || impact.FindingCount != 2 {
		t.Fatalf("summary = %+v", impact)
	}
}
