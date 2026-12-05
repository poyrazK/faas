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
// applies at once. Owners and admins act directly; a key does only when it
// is an organization key whose role is owner or admin and that carries
// protected_environments:direct.
func ActsDirectly(a Actor) bool {
	if a.Personal {
		return true
	}
	if !privileged(a.Role) {
		return false
	}
	return !a.Key || (a.KeyDirect && privileged(a.KeyRole))
}

// Hold reports whether a change by a waits for approval.
func Hold(protected bool, a Actor) bool {
	return protected && !ActsDirectly(a)
}

// TTL is how long a held change waits for a decision.
func TTL() time.Duration { return api.ProtectedChangeTTLDefault }

// TrafficProblem refuses traffic, given by someone who does not act
// directly, for a release staged in a protected environment unless its held
// change was approved. live is the release's pending or approved change; ok
// is false when it has none.
func TrafficProblem(live state.EnvironmentChange, ok bool, release, environment string, now time.Time) *api.Problem {
	if ok && live.State == state.EnvironmentChangeApproved {
		return nil
	}
	if ok && live.Status(now) == state.EnvironmentChangePending {
		return api.ErrEnvironmentChangeHeld(release, environment, live.ID)
	}
	return api.ErrEnvironmentChangeHeld(release, environment, "")
}

// Decider is who decides a held change.
type Decider struct {
	AccountID string
	// Key is set when the decision comes with an API key.
	Key bool
}

// DecisionProblem refuses a decision: keys cannot decide, nobody decides
// their own change, a rejection needs a reason, and only a pending change
// that has not expired is decided. The caller has checked the decider is an
// owner or admin.
func DecisionProblem(c state.EnvironmentChange, d Decider, approve bool, comment string, now time.Time) *api.Problem {
	if d.Key {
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
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Comment too long",
			"comment holds at most 1000 bytes")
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
	Message   string `json:"message,omitempty"`
}

// EncodeSummary encodes a summary for storage.
func EncodeSummary(s DeploySummary) json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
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
		State: string(c.Status(now)), App: n.App, Deployment: c.DeploymentID, Summary: c.Summary,
		RequestedBy: c.RequestedByPrincipal, DecidedBy: c.DecidedByPrincipal, Comment: c.DecisionComment,
		CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, DecidedAt: c.DecidedAt,
	}
	if n.BaseURL != "" {
		v.URL = strings.TrimRight(n.BaseURL, "/") + "/dashboard/changes/" + url.PathEscape(c.ID)
	}
	if v.State == api.EnvironmentChangePending {
		v.ApproveCommand = "gregale environment change approve " + c.ID
	}
	return v
}
