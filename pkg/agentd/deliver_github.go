package agentd

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Reviews, checks and pull requests (ADR-20261224190100). githubd writes
// them; the store checked their content when the run finished.

// ResultWriter writes agent results; *githubdgrpc.Client implements it.
type ResultWriter = githubdgrpc.AgentResultService

// WithGitHubResults lets the worker write reviews and checks, and, with
// files, pull requests. files is the artifact store holding the runs' output
// files.
func (d *Deliverer) WithGitHubResults(w ResultWriter, files storage.StorageBackend) *Deliverer {
	d.results, d.files = w, files
	return d
}

func (d *Deliverer) deliverResult(ctx context.Context, c agentstore.DeliveryClaim) agentstore.DeliveryResult {
	if d.results == nil {
		return retry("github_unavailable", "this agentd replica cannot reach githubd")
	}
	target := githubdgrpc.AgentTarget{AccountID: c.AccountID, InstallationID: c.InstallationID, Repository: c.Repository,
		Number: c.Number, Commit: c.Commit, Marker: c.Key}
	var written githubdgrpc.AgentResult
	var err error
	switch c.Destination {
	case api.AgentDeliveryGitHubReview:
		var review api.AgentReview
		if err := json.Unmarshal([]byte(c.Body), &review); err != nil {
			return rejected("invalid_delivery", "the stored review is unreadable")
		}
		written, err = d.results.CreateAgentReview(ctx, target, review)
	case api.AgentDeliveryGitHubCheck:
		var check api.AgentCheck
		if err := json.Unmarshal([]byte(c.Body), &check); err != nil {
			return rejected("invalid_delivery", "the stored check is unreadable")
		}
		name := "Gregale agent: " + c.AgentName
		if c.Team != "" {
			name = "Gregale team: " + c.Team
		}
		written, err = d.results.WriteAgentCheck(ctx, target, name, check)
	default:
		pr, stop := d.pullRequest(ctx, c)
		if stop != nil {
			return *stop
		}
		written, err = d.results.OpenAgentPullRequest(ctx, target, pr)
	}
	if err != nil {
		return classifyGitHub(err)
	}
	return agentstore.DeliveryResult{Outcome: agentstore.DeliveryDelivered, Code: "delivered",
		ExternalID: strconv.FormatInt(written.ID, 10), URL: written.URL}
}

// pullRequest builds the pull request from the changes guest-init collected.
// stop is set when there is none to open.
func (d *Deliverer) pullRequest(ctx context.Context, c agentstore.DeliveryClaim) (pr githubdgrpc.AgentPullRequest, stop *agentstore.DeliveryResult) {
	end := func(r agentstore.DeliveryResult) (githubdgrpc.AgentPullRequest, *agentstore.DeliveryResult) {
		return githubdgrpc.AgentPullRequest{}, &r
	}
	var content api.AgentPullRequest
	if err := json.Unmarshal([]byte(c.Body), &content); err != nil {
		return end(rejected("invalid_delivery", "the stored pull request is unreadable"))
	}
	changes, err := d.repositoryChanges(ctx, c)
	if err != nil {
		return end(retry("output_unavailable", err.Error()))
	}
	switch {
	case changes.Error != "":
		return end(rejected("changes_too_large", changes.Error))
	case len(changes.Files) == 0:
		return end(agentstore.DeliveryResult{Outcome: agentstore.DeliveryDelivered, Code: "no_changes",
			Message: "the run changed no files, so there is no pull request"})
	}
	author := "agent"
	if c.Team != "" {
		author = "team `" + c.Team + "`, agent"
	}
	if content.Title == "" && c.Team != "" {
		content.Title = "Changes from team " + c.Team
	} else if content.Title == "" {
		content.Title = "Changes from agent " + c.AgentName
	}
	pr = githubdgrpc.AgentPullRequest{Branch: agentBranch(c), Base: c.Branch, Title: content.Title,
		Body: content.Body + fmt.Sprintf("\n\n---\nOpened by the Gregale %s `%s`, run `%s`.", author, c.AgentName, c.RunID)}
	for _, f := range changes.Files {
		pr.Files = append(pr.Files, githubdgrpc.AgentFileChange{Path: f.Path, Mode: f.Mode, Content: f.Content, Deleted: f.Deleted})
	}
	return pr, nil
}

// agentBranch is named for the run, so a repeated attempt finds its branch.
func agentBranch(c agentstore.DeliveryClaim) string {
	return "gregale/agent/" + c.AgentName + "-" + c.RunID
}

func (d *Deliverer) repositoryChanges(ctx context.Context, c agentstore.DeliveryClaim) (agentrunproto.RepositoryChanges, error) {
	var changes agentrunproto.RepositoryChanges
	for _, f := range c.Files {
		if f.Name != api.AgentRepositoryChangesFile {
			continue
		}
		if d.files == nil {
			return changes, fmt.Errorf("this agentd replica has no artifact store")
		}
		raw, err := readOutputFile(ctx, d.files, f)
		if err != nil {
			return changes, err
		}
		if err := json.Unmarshal(raw, &changes); err != nil {
			return changes, fmt.Errorf("the run's repository changes are unreadable")
		}
		return changes, nil
	}
	return changes, fmt.Errorf("the run's repository changes are missing")
}
