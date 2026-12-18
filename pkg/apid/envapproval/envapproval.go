// Package envapproval decides whether a change to a protected project
// environment applies at once or waits for an owner's or admin's approval
// (ADR-20261205155648). It holds no I/O: apid gathers the facts.
package envapproval

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Actor is who makes a change.
type Actor struct {
	// Personal is set when the environment belongs to a personal account:
	// its one person is the owner, and its keys act as the owner.
	Personal bool
	// Role is the caller's role in the organization, "" when unknown.
	Role state.OrgRole
	// Key is set when the change comes with an API key or a deploy bearer.
	Key bool
	// HolderKey is set when that key acts as its holder: an account key
	// or one bound to the holder's personal organization, as `gregale
	// login` mints. Such a key carries its holder's role.
	HolderKey bool
	// KeyRole is the organization key's own role; personal and legacy keys
	// have none.
	KeyRole state.OrgRole
	// KeyDirect is set when the key carries protected_environments:direct.
	KeyDirect bool
}

func privileged(role state.OrgRole) bool {
	return role == state.OrgRoleOwner || role == state.OrgRoleAdmin
}

// ActsDirectly reports whether a's change to a protected environment
// applies at once. Owners and admins act directly, in person or with a key
// that acts as them; an organization key does only when its role is owner
// or admin and it carries protected_environments:direct.
func ActsDirectly(a Actor) bool {
	if a.Personal {
		return true
	}
	if !privileged(a.Role) {
		return false
	}
	return !a.Key || a.HolderKey || (a.KeyDirect && privileged(a.KeyRole))
}

// Hold reports whether a change by a waits for approval.
func Hold(protected bool, a Actor) bool {
	return protected && !ActsDirectly(a)
}

// TTL is how long a held change waits for a decision.
func TTL() time.Duration { return api.ProtectedChangeTTLDefault }

// TrafficProblem refuses traffic, given by someone who does not act
// directly, for a release staged in a protected environment unless its held
// change was approved. c is the release's latest change; ok is false when it
// has none.
func TrafficProblem(c state.EnvironmentChange, ok bool, release, project, environment string, now time.Time) *api.Problem {
	if ok && c.State == state.EnvironmentChangeApproved {
		return nil
	}
	if !ok {
		return api.ErrEnvironmentChangeHeld(release, project, environment, "")
	}
	if status := c.Status(now); status != state.EnvironmentChangePending {
		return api.ErrEnvironmentChangeClosed(release, environment, c.ID, string(status))
	}
	return api.ErrEnvironmentChangeHeld(release, project, environment, c.ID)
}

// Decider is who decides a held change.
type Decider struct {
	AccountID string
	// OrgKey is set when the decision comes with an organization API key,
	// one that does not act as its holder.
	OrgKey bool
}

// DecisionProblem refuses a decision: organization keys cannot decide,
// nobody decides
// their own change, a rejection needs a reason, and only a pending change
// that has not expired is decided. The caller has checked the decider is an
// owner or admin.
func DecisionProblem(c state.EnvironmentChange, d Decider, approve bool, comment string, now time.Time) *api.Problem {
	if d.OrgKey {
		return api.ErrEnvironmentChangeSessionRequired()
	}
	if status := c.Status(now); status != state.EnvironmentChangePending {
		return api.ErrEnvironmentChangeNotPending(c.ID, string(status))
	}
	if c.RequestedByAccountID != "" && c.RequestedByAccountID == d.AccountID {
		return api.ErrEnvironmentChangeSelfApproval()
	}
	comment = strings.TrimSpace(comment)
	if len(comment) > api.ProtectedChangeCommentMax {
		return api.ErrEnvironmentChangeCommentTooLong(len(comment))
	}
	if !approve && comment == "" {
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Reason required",
			"say why you reject the change in comment")
	}
	return nil
}

// DeploySummary is what the approver sees of a held deploy.
type DeploySummary struct {
	Release   string `json:"release"`
	Source    string `json:"source,omitempty"`
	CommitSHA string `json:"commit_sha,omitempty"`
}

// EncodeSummary encodes a summary for storage.
func EncodeSummary(s DeploySummary) json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// RollbackSummary is what the approver sees of a held rollback. From is the
// release serving when it was asked for: an approved rollback runs only
// while that release still serves, so it cannot be replayed later.
type RollbackSummary struct {
	Release        string `json:"release"`
	From           string `json:"from,omitempty"`
	FromDeployment string `json:"from_deployment,omitempty"`
	To             string `json:"to"`
}

// EncodeRollbackSummary encodes a rollback summary for storage.
func EncodeRollbackSummary(s RollbackSummary) json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}

// ApprovedRollbackApplies reports whether an approved rollback lets someone
// who does not act directly roll back now: it was not used yet, the release
// it replaces still serves and it was approved within ttl.
func ApprovedRollbackApplies(c state.EnvironmentChange, currentID string, ttl time.Duration, now time.Time) bool {
	if c.Kind != state.EnvironmentChangeRollback || c.State != state.EnvironmentChangeApproved || c.DecidedAt == nil || c.AppliedAt != nil {
		return false
	}
	var summary RollbackSummary
	if json.Unmarshal(c.Summary, &summary) != nil || summary.FromDeployment != currentID {
		return false
	}
	return now.Sub(*c.DecidedAt) < ttl
}

// Names are the slugs a view shows in place of ids.
type Names struct {
	Project     string
	Environment string
	App         string
	// BaseURL is the dashboard origin, without a trailing slash.
	BaseURL string
}

// View is the API view of a held change.
func View(c state.EnvironmentChange, n Names, now time.Time) api.EnvironmentChange {
	v := api.EnvironmentChange{
		ID: c.ID, Project: n.Project, Environment: n.Environment, Kind: string(c.Kind),
		State: string(c.Status(now)), App: n.App, Deployment: c.DeploymentID, RollbackTo: c.RollbackDeploymentID, Summary: c.Summary,
		RequestedBy: c.RequestedByPrincipal, DecidedBy: c.DecidedByPrincipal, Comment: c.DecisionComment,
		CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, DecidedAt: c.DecidedAt,
	}
	if n.BaseURL != "" {
		v.URL = strings.TrimRight(n.BaseURL, "/") + "/dashboard/changes/" + url.PathEscape(c.ID)
	}
	if v.State == api.EnvironmentChangePending {
		v.ApproveCommand = api.EnvironmentChangeApproveCommand(n.Project, n.Environment, c.ID)
	}
	return v
}
