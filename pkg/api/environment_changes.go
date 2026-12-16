package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Changes held in a protected project environment until an owner or admin
// of the organization decides them.

// Held change states. "expired" is a pending change nobody decided in time.
const (
	EnvironmentChangePending    = "pending"
	EnvironmentChangeApproved   = "approved"
	EnvironmentChangeRejected   = "rejected"
	EnvironmentChangeSuperseded = "superseded"
	EnvironmentChangeExpired    = "expired"
)

// EnvironmentChange is a change held in a protected environment.
type EnvironmentChange struct {
	ID          string `json:"id"`
	Project     string `json:"project"`
	Environment string `json:"environment"`
	// Kind is "deploy", a release staged without traffic that starts once
	// approved; "rollback", a rollback to an earlier release that runs once
	// approved; or "config", "scaling" or "routing", a request that applies
	// when its requester repeats it once approved.
	Kind  string `json:"kind"`
	State string `json:"state"`
	App   string `json:"app,omitempty"`
	// Deployment is the staged release a held deploy starts.
	Deployment string `json:"deployment,omitempty"`
	// RollbackTo is the earlier release a held rollback restores.
	RollbackTo string `json:"rollback_to,omitempty"`
	// Summary describes the change for the approver: for a deploy, its
	// source and commit. It never holds a secret value.
	Summary     json.RawMessage `json:"summary,omitempty"`
	RequestedBy string          `json:"requested_by"`
	DecidedBy   string          `json:"decided_by,omitempty"`
	Comment     string          `json:"comment,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	ExpiresAt   time.Time       `json:"expires_at"`
	DecidedAt   *time.Time      `json:"decided_at,omitempty"`
	// URL is the change's page, where an owner or admin decides it.
	URL string `json:"url,omitempty"`
	// ApproveCommand decides the change from the CLI.
	ApproveCommand string `json:"approve_command,omitempty"`
}

// ListEnvironmentChangesResponse is GET
// /v1/projects/{slug}/environments/{environment}/changes.
type ListEnvironmentChangesResponse struct {
	Changes []EnvironmentChange `json:"changes"`
}

// DecideEnvironmentChangeRequest is the body of POST
// /v1/environment-changes/{id}/approve and /reject. A rejection needs a
// comment.
type DecideEnvironmentChangeRequest struct {
	Comment string `json:"comment,omitempty"`
}

// DecideEnvironmentChangeResponse reports a decision. Approving a held deploy
// unlocks its staged release; the caller then starts it with
// POST /v1/deployments/{id}/promote.
type DecideEnvironmentChangeResponse struct {
	Change EnvironmentChange `json:"change"`
}

const (
	// CodeEnvironmentChangeHeld means the release waits for an owner or
	// admin to approve its held change in a protected environment, so it
	// takes no traffic until then.
	CodeEnvironmentChangeHeld = "environment_change_held"
	// CodeEnvironmentChangeApprovalRequired means a configuration, scaling
	// or routing request in a protected environment waits for an owner or
	// admin; repeating the same request once it is approved applies it.
	CodeEnvironmentChangeApprovalRequired = "environment_change_approval_required"
	// CodeEnvironmentChangeNotPending means the held change was already
	// decided, superseded by a newer one, or expired.
	CodeEnvironmentChangeNotPending = "environment_change_not_pending"
	// CodeEnvironmentChangeSelfApproval means the requester tried to decide
	// their own change.
	CodeEnvironmentChangeSelfApproval = "environment_change_self_approval"
	// CodeEnvironmentChangeSessionRequired means a decision came from an API
	// key: deciding a held change needs a signed-in person.
	CodeEnvironmentChangeSessionRequired = "environment_change_session_required"
)

// ErrEnvironmentChangeHeld refuses traffic for a release whose held change
// is not approved.
func ErrEnvironmentChangeHeld(release, project, environment, changeID string) *Problem {
	p := NewProblem(http.StatusConflict, CodeEnvironmentChangeHeld, "Release waits for approval",
		fmt.Sprintf("%s is held in the protected %s environment until an owner or admin approves it.", release, environment))
	if changeID != "" {
		return p.WithHint("Ask an owner or admin to run `" + EnvironmentChangeApproveCommand(project, environment, changeID) + "`.")
	}
	return p.WithHint("Deploy it again to ask for approval, or ask an owner or admin to deploy it.")
}

// ErrEnvironmentChangeApprovalRequired answers a held request: 428 with the
// change, the path its status is read from, and how it is decided.
func ErrEnvironmentChangeApprovalRequired(change EnvironmentChange, statusPath string) *Problem {
	p := NewProblem(http.StatusPreconditionRequired, CodeEnvironmentChangeApprovalRequired, "Change waits for approval",
		fmt.Sprintf("The %s environment is protected: this %s change waits for an owner or admin to approve it. Nothing changed yet.", change.Environment, change.Kind)).
		WithHint("Ask an owner or admin to run `" + EnvironmentChangeApproveCommand(change.Project, change.Environment, change.ID) +
			"`, then repeat the same command; with --wait-for-approval the CLI waits and repeats it for you.")
	p.EnvironmentChange, p.EnvironmentChangePath = &change, statusPath
	return p
}

// ErrEnvironmentChangeClosed refuses traffic for a release whose held change
// was rejected, superseded or expired: it can no longer be approved.
func ErrEnvironmentChangeClosed(release, environment, changeID, status string) *Problem {
	return NewProblem(http.StatusConflict, CodeEnvironmentChangeHeld, "Release was not approved",
		fmt.Sprintf("%s is staged in the protected %s environment, and its held change %s is %s: it can no longer be approved.", release, environment, changeID, status)).
		WithHint("Deploy it again to ask for approval, or ask an owner or admin to give it traffic.")
}

// ErrEnvironmentChangeNotFound reports a held change that does not exist in
// the addressed environment, or held changes that are not available.
func ErrEnvironmentChangeNotFound(id string) *Problem {
	if id == "" {
		return NewProblem(http.StatusNotFound, CodeNotFound, "Not found", "held changes are not available for this project.")
	}
	return NewProblem(http.StatusNotFound, CodeNotFound, "Held change not found",
		fmt.Sprintf("no held change %s exists in this environment.", id))
}

// ErrEnvironmentChangeNotPending refuses a decision on a change that is no
// longer pending.
func ErrEnvironmentChangeNotPending(id, state string) *Problem {
	return NewProblem(http.StatusConflict, CodeEnvironmentChangeNotPending, "Change is not pending",
		fmt.Sprintf("held change %s is %s and can no longer be decided.", id, state))
}

// ErrEnvironmentChangeSelfApproval refuses a requester deciding their own
// change.
func ErrEnvironmentChangeSelfApproval() *Problem {
	return NewProblem(http.StatusForbidden, CodeEnvironmentChangeSelfApproval, "Cannot decide your own change",
		"another owner or admin of the organization must decide a change you asked for.")
}

// ErrEnvironmentChangeSessionRequired refuses an API key deciding a change.
func ErrEnvironmentChangeSessionRequired() *Problem {
	return NewProblem(http.StatusForbidden, CodeEnvironmentChangeSessionRequired, "Sign in to decide",
		"held changes are decided by an owner or admin in person, not by an organization API key.").
		WithHint("Decide with your own `gregale login`, or open the change's page.")
}

// EnvironmentChangeApproveCommand is the CLI command that approves a held
// change.
func EnvironmentChangeApproveCommand(project, environment, changeID string) string {
	return "gregale environment change approve " + project + " " + environment + " " + changeID
}

// ErrEnvironmentChangeCommentTooLong refuses a decision comment over
// ProtectedChangeCommentMax bytes.
func ErrEnvironmentChangeCommentTooLong(observed int) *Problem {
	return NewProblem(http.StatusBadRequest, CodeValidation, "Comment too long",
		fmt.Sprintf("comment holds at most %d bytes; got %d.", ProtectedChangeCommentMax, observed)).
		WithLimit(ProtectedChangeCommentMax, int64(observed)).
		WithDocs(docsBase + "/release-controls#protected-environments")
}

// ErrHeldDeployChangesSettings refuses a deploy held for approval whose
// gregale.yaml would change the app's settings: an approval covers the
// release, so settings that would apply before it are refused instead.
// changed names what would change.
func ErrHeldDeployChangesSettings(release, environment string, changed []string) *Problem {
	return NewProblem(http.StatusConflict, CodeProjectEnvironmentApprovalRequired, "Protected environment",
		fmt.Sprintf("%s's deploy to the protected %s environment waits for approval, but its gregale.yaml changes the app's %s, which would apply before approval.",
			release, environment, strings.Join(changed, ", "))).
		WithHint("Deploy without those changes to ask for approval, or ask an owner or admin to deploy them.").
		WithDocs(docsBase + "/release-controls#protected-environments")
}

// ErrProtectedChangeNeedsApprover refuses a change a protected environment
// cannot hold for approval yet (ADR-20261205155648 slices 3 and 4): until it
// can wait like a deploy, only an owner or admin makes it there. what names
// the change ("changing environment variables and secrets", say).
func ErrProtectedChangeNeedsApprover(environment, what string) *Problem {
	return NewProblem(http.StatusConflict, CodeProjectEnvironmentApprovalRequired, "Protected environment",
		fmt.Sprintf("The %s environment is protected: %s there needs an owner or admin.", environment, what)).
		WithHint("Ask an owner or admin to make the change. Deploys to a protected environment wait for approval instead.").
		WithDocs(docsBase + "/release-controls#protected-environments")
}
