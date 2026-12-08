package api

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	GitHubReleaseCheckPending     = "pending"
	GitHubReleaseCheckFailed      = "failed"
	GitHubReleaseCheckPassed      = "passed"
	GitHubReleaseCheckUnavailable = "unavailable"
)

const StagedDeploymentCheckRunPrefix = "gregale-deployment-check:"
const StagedDeploymentCheckReady = "Gregale staged candidate ready for required CI"

var githubReleaseWorkflow = regexp.MustCompile(`^\.github/workflows/[A-Za-z0-9_-][A-Za-z0-9_.-]*\.ya?ml$`)

// ParseGitHubReleaseCheck splits a repository-relative workflow path and the
// exact display name of the job. Job IDs and matrix prefixes are not aliases.
func ParseGitHubReleaseCheck(selector string) (workflow, job string, valid bool) {
	workflow, job, valid = strings.Cut(selector, ":")
	valid = valid && len(selector) <= 512 && githubReleaseWorkflow.MatchString(workflow) &&
		job != "" && job == strings.TrimSpace(job) && !strings.Contains(job, "${{") &&
		strings.IndexFunc(job, unicode.IsControl) == -1
	return workflow, job, valid
}

type GitHubReleaseCheckEvidence struct {
	Workflow                     string `json:"workflow"`
	Job                          string `json:"job"`
	Status                       string `json:"status"`
	CommitSHA                    string `json:"commit_sha"`
	RunURL                       string `json:"run_url,omitempty"`
	Attempt                      int64  `json:"attempt,omitempty"`
	DeploymentID                 string `json:"deployment_id,omitempty"`
	Retryable                    bool   `json:"retryable,omitempty"`
	DeploymentAttestationMissing bool   `json:"deployment_attestation_missing,omitempty"`
}

func (e GitHubReleaseCheckEvidence) Detail() string {
	if e.DeploymentAttestationMissing {
		return "The GitHub Actions job passed without recording access to this staged deployment. Check the deployment-check action and rerun the job."
	}
	if e.DeploymentID != "" {
		switch e.Status {
		case GitHubReleaseCheckPending:
			return "Wait for the required GitHub Actions job for this staged deployment."
		case GitHubReleaseCheckFailed:
			return "Rerun the required job from this staged deployment's GitHub Actions run."
		default:
			return "Gregale could not verify the required job and its access to this staged deployment. Check the workflow configuration and Actions access, then rerun the job."
		}
	}
	switch e.Status {
	case GitHubReleaseCheckPending:
		return "Wait for the required GitHub Actions job to finish for this commit."
	case GitHubReleaseCheckFailed:
		return "Open the matching GitHub Actions run and rerun the required job for this commit."
	default:
		return "Gregale could not verify the required GitHub Actions job. Check repository access and Actions read permission, then retry."
	}
}
