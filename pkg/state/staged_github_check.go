package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

var ErrStagedGitHubCheckRequired = errors.New("staged release has no passing GitHub Actions job")

type StagedGitHubCheck struct {
	Selector         string `json:"selector,omitempty"`
	Repository       string `json:"repository"`
	RepositoryID     int64  `json:"repository_id"`
	InstallationID   int64  `json:"installation_id"`
	Branch           string `json:"branch"`
	DeploymentScoped bool   `json:"deployment_scoped,omitempty"`
	// Leave Selector empty for these checks. An older APID then rejects
	// the stored requirement instead of looking up a commit-wide result.
	DeploymentSelector string                     `json:"deployment_selector,omitempty"`
	Policy             *api.DeploymentCheckPolicy `json:"policy,omitempty"`
}

func (c StagedGitHubCheck) JobSelector() string {
	if c.DeploymentScoped {
		return c.DeploymentSelector
	}
	return c.Selector
}

func (c StagedGitHubCheck) JobSelectors() []string {
	if c.Policy != nil {
		return c.Policy.RequiredChecks
	}
	return []string{c.JobSelector()}
}

func (c StagedGitHubCheck) sameRequirement(other StagedGitHubCheck) bool {
	left, right := c.Policy, other.Policy
	c.Policy, other.Policy = nil, nil
	if c != other {
		return false
	}
	if left == nil || right == nil {
		return left == right
	}
	return left.Revision == right.Revision && slices.Equal(left.RequiredChecks, right.RequiredChecks)
}

func (d Deployment) StagedGitHubRequirement() *StagedGitHubCheck {
	var stages struct {
		GitHubCheck json.RawMessage `json:"staged_github_check"`
	}
	if json.Unmarshal(d.StageState, &stages) != nil {
		return nil
	}
	return decodeStagedGitHubCheck(stages.GitHubCheck)
}

type stagedGitHubTrafficKey struct {
	id uuid.UUID
}
type stagedGitHubTrafficProof struct {
	commitSHA string
	check     StagedGitHubCheck
	expires   time.Time
}

// WithPassingStagedGitHubCheck carries APID's fresh check through the locked
// traffic write. Public headers and request fields cannot supply this proof.
func WithPassingStagedGitHubCheck(ctx context.Context, d Deployment, check StagedGitHubCheck) context.Context {
	id, err := uuid.Parse(d.ID)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, stagedGitHubTrafficKey{id}, stagedGitHubTrafficProof{
		commitSHA: d.CommitSHA, check: check, expires: time.Now().Add(30 * time.Second),
	})
}

func (d Deployment) checkStagedGitHubTraffic(ctx context.Context, percent int) error {
	if percent <= d.TrafficPercent {
		return nil
	}
	return d.requirePassingStagedGitHubCheck(ctx, d.StagedGitHubRequirement())
}

func decodeStagedGitHubCheck(raw []byte) *StagedGitHubCheck {
	if len(raw) == 0 {
		return nil
	}
	var check *StagedGitHubCheck
	if json.Unmarshal(raw, &check) != nil {
		return &StagedGitHubCheck{}
	}
	return check
}

func (d Deployment) requirePassingStagedGitHubCheck(ctx context.Context, check *StagedGitHubCheck) error {
	if check == nil {
		return nil
	}
	id, err := uuid.Parse(d.ID)
	proof, ok := ctx.Value(stagedGitHubTrafficKey{id}).(stagedGitHubTrafficProof)
	if err != nil || !ok || proof.commitSHA != d.CommitSHA || !proof.check.sameRequirement(*check) || !time.Now().Before(proof.expires) {
		return ErrStagedGitHubCheckRequired
	}
	return nil
}
