package api

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"
)

// PreviewReproductionPlan is the read-only handoff for a current single-app
// GitHub PR preview. Configuration contains names only, even for a blocked head.
type PreviewReproductionPlan struct {
	PreviewSlug       string   `json:"preview_slug"`
	ParentApp         string   `json:"parent_app"`
	RepoFullName      string   `json:"repo_full_name"`
	PRNumber          int      `json:"pr_number"`
	CommitSHA         string   `json:"commit_sha"`
	SourceRoot        string   `json:"source_root"`
	DeploymentID      string   `json:"deployment_id,omitempty"`
	RequirementsKnown bool     `json:"requirements_known"`
	RequiredKeys      []string `json:"required_keys"`
	PostgresKeys      []string `json:"postgres_keys"`
	Command           string   `json:"command"`
}

func ValidPreviewReproductionRoot(root string) bool {
	return fs.ValidPath(root) && len(root) <= 1024 && !strings.ContainsAny(root, `\:`) && strings.IndexFunc(root, unicode.IsControl) < 0
}

// LocalCommand renders the handoff using the already-validated target and
// commit. Omit the environment file when local PostgreSQL supplies every key.
func (p PreviewReproductionPlan) LocalCommand() string {
	command := fmt.Sprintf("gregale dev --local --from-preview %s --head %s", p.PreviewSlug, p.CommitSHA)
	offlinePostgres := slices.Contains(p.PostgresKeys, "DATABASE_URL")
	if offlinePostgres {
		command += " --offline --postgres"
	}
	for _, key := range p.RequiredKeys {
		if key != "DATABASE_URL" || !offlinePostgres {
			return command + " --env-file .env.dev"
		}
	}
	return command
}

// LocalReproduction returns a plan only when it matches the current recorded
// head and root deployment, including a head that is still blocked.
func (e PreviewEnvironmentStatusResponse) LocalReproduction() *PreviewReproductionPlan {
	p := e.Reproduction
	if p == nil || e.Phase == "closed" || len(e.Members) != 1 || p.PreviewSlug != e.RootSlug || p.PreviewSlug != e.Members[0].Slug ||
		p.CommitSHA != e.CommitSHA || p.PRNumber != e.PRNumber || p.RepoFullName != e.RepoFullName ||
		p.DeploymentID != e.Members[0].DeploymentID || !ValidPreviewAppSlug(p.PreviewSlug) || !ValidAppSlug(p.ParentApp) ||
		!ValidAgentRepository(p.RepoFullName) || !ValidSourceConfigurationCommit(p.CommitSHA) || p.PRNumber <= 0 ||
		!ValidPreviewReproductionRoot(p.SourceRoot) || (p.DeploymentID != "" && !ValidDeploymentResponseCheckID(p.DeploymentID)) {
		return nil
	}
	for _, key := range p.RequiredKeys {
		if ValidateSecretKey(key) != nil {
			return nil
		}
	}
	for _, key := range p.PostgresKeys {
		if !slices.Contains(p.RequiredKeys, key) {
			return nil
		}
	}
	plan := *p
	plan.Command = plan.LocalCommand()
	return &plan
}
