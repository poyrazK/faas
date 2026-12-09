package previewregression

import (
	"context"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// ReleaseChanges carries the release diff for a confirmed boundary. Runtime
// changes name the settings without copying command arguments into handoffs.
type ReleaseChanges struct {
	Status           string                       `json:"status"`
	FromDeploymentID string                       `json:"from_deployment_id"`
	ToDeploymentID   string                       `json:"to_deployment_id"`
	Code             *api.ReleaseDiffCode         `json:"code,omitempty"`
	Config           *api.ReleaseDiffConfig       `json:"config,omitempty"`
	Dependencies     *api.ReleaseDiffDependencies `json:"dependencies,omitempty"`
	RuntimeFields    []string                     `json:"runtime_fields,omitempty"`
	Lines            []string                     `json:"lines"`
}

func (r *Result) ReadChanges(ctx context.Context, client *api.Client) {
	r.SetChanges(api.ReleaseDiff{})
	if r.ReleaseDiff == nil {
		return
	}
	diff, err := client.GetReleaseDiff(ctx, r.FirstFailing.DeploymentID, r.LastPassing.DeploymentID)
	if err == nil {
		r.SetChanges(diff)
	}
}

// SetChanges accepts a native diff only when both sides match the proved pair.
func (r *Result) SetChanges(diff api.ReleaseDiff) {
	r.ReleaseDiff = nil
	if r.Outcome != Confirmed || r.LastPassing == nil || r.FirstFailing == nil {
		return
	}
	r.ReleaseDiff = &ReleaseChanges{Status: "unavailable", FromDeploymentID: r.LastPassing.DeploymentID,
		ToDeploymentID: r.FirstFailing.DeploymentID, Lines: []string{"Release changes are unavailable for this pair."}}
	if diff.App != r.Preview || diff.From == nil || !diffSideMatches(*diff.From, *r.LastPassing, r.PRNumber) ||
		!diffSideMatches(diff.To, *r.FirstFailing, r.PRNumber) ||
		diff.Code.FromCommit != r.LastPassing.CommitSHA || diff.Code.ToCommit != r.FirstFailing.CommitSHA {
		return
	}
	changes := r.ReleaseDiff
	changes.Status = "available"
	code := diff.Code
	code.CompareURL = pinnedCompareURL(code.CompareURL, code.FromCommit, code.ToCommit)
	changes.Code, changes.Config, changes.Dependencies = &code, &diff.Config, &diff.Dependencies
	for _, setting := range diff.Runtime {
		changes.RuntimeFields = append(changes.RuntimeFields, setting.Field)
	}
	if diff.Database.Changed {
		changes.RuntimeFields = append(changes.RuntimeFields, "release_command")
	}
	changes.Lines = changes.summaryLines()
}

func diffSideMatches(side api.ReleaseDiffSide, release Release, pr int) bool {
	return side.DeploymentID == release.DeploymentID && side.Commit == release.CommitSHA &&
		side.Revision == release.Revision && side.PRNumber == pr
}

func pinnedCompareURL(raw, from, to string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || from == to {
		return ""
	}
	repo, ok := strings.CutSuffix(strings.TrimPrefix(u.Path, "/"), "/compare/"+from+"..."+to)
	if !ok || !api.ValidAgentRepository(repo) {
		return ""
	}
	return raw
}

func (c ReleaseChanges) summaryLines() []string {
	var lines []string
	if c.Code.FromCommit != c.Code.ToCommit {
		lines = append(lines, "Source commit changed.")
	}
	if c.Code.ImageChanged {
		lines = append(lines, "Deployment image changed.")
	}
	if c.Code.Changed && c.Code.FromCommit == c.Code.ToCommit && !c.Code.ImageChanged {
		lines = append(lines, "Source archive changed.")
	}
	for _, field := range c.RuntimeFields {
		lines = append(lines, "Runtime setting changed · "+field)
	}
	if c.Config.Known {
		for _, key := range c.Config.Variables {
			lines = append(lines, "Variable "+key.Key+" · "+key.Change)
		}
		for _, key := range c.Config.Secrets {
			lines = append(lines, "Secret "+key.Key+" · "+key.Change)
		}
	} else {
		lines = append(lines, "Configuration changes unknown.")
	}
	if c.Dependencies.Known {
		for _, p := range c.Dependencies.Added {
			lines = append(lines, "Package "+p.Name+" added · "+p.To)
		}
		for _, p := range c.Dependencies.Removed {
			lines = append(lines, "Package "+p.Name+" removed · "+p.From)
		}
		for _, p := range c.Dependencies.Changed {
			lines = append(lines, "Package "+p.Name+" changed · "+p.From+" → "+p.To)
		}
		if c.Dependencies.Truncated {
			lines = append(lines, "Package changes were truncated.")
		}
	} else {
		lines = append(lines, "Package changes unknown.")
	}
	if len(lines) == 0 {
		lines = append(lines, "No changes found in the available release records.")
	}
	return lines
}
