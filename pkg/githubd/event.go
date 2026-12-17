// Webhook event decoders (slice 7 push; issue #272 PR-preview
// environments pull_request). Mirrors the GitHub webhook bodies —
// only the fields githubd cares about are decoded. The upstream
// GitHub schema is much richer; we keep the surface narrow so a
// schema change on GitHub's side is a local edit here.
package githubd

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrPullRequestActionIgnored marks a pull_request action previews do not
// act on (labeled, edited, review_requested, ...). GitHub sends every action
// to an App subscribed to pull_request, so this is an ignored delivery, not a
// malformed one.
var ErrPullRequestActionIgnored = errors.New("githubd: pull_request action not in {opened,synchronize,reopened,ready_for_review,converted_to_draft,closed}")

// PullRequestAction enumerates the GitHub `pull_request` webhook
// actions githubd reacts to. Anything not in this set is logged
// and ignored — GitHub emits ~10 actions and we only want the
// "PR was updated" trio plus "closed" for teardown.
type PullRequestAction string

const (
	PullRequestActionOpened      PullRequestAction = "opened"
	PullRequestActionSynchronize PullRequestAction = "synchronize"
	PullRequestActionReopened    PullRequestAction = "reopened"
	PullRequestActionClosed      PullRequestAction = "closed"
	// PullRequestActionReadyForReview marks a draft ready. A project that
	// does not preview drafts gets the preview here (ADR-20261030070000).
	PullRequestActionReadyForReview PullRequestAction = "ready_for_review"
	// PullRequestActionConvertedToDraft turns a PR back into a draft. A
	// project that does not preview drafts retires its preview here
	// (ADR-20261031120000); otherwise it changes nothing.
	PullRequestActionConvertedToDraft PullRequestAction = "converted_to_draft"
)

// IsPreviewAction reports whether the action is one of the four
// PR-preview events the decoder recognises. Used by
// handlePullRequest to short-circuit on unknown actions.
func (a PullRequestAction) IsPreviewAction() bool {
	switch a {
	case PullRequestActionOpened,
		PullRequestActionSynchronize,
		PullRequestActionReopened,
		PullRequestActionReadyForReview,
		PullRequestActionConvertedToDraft,
		PullRequestActionClosed:
		return true
	default:
		return false
	}
}

// PullRequestEvent is the subset of the GitHub pull_request webhook
// githubd parses to provision or tear down a preview environment
// (issue #272, ADR-094). The body is shared across all four
// preview actions; downstream code keys off `Action`.
//
// Decoded from the raw request body inside handlePullRequest.
// The caller verifies the HMAC signature BEFORE invoking the
// decoder — DecodePullRequest only surfaces parse errors.
type PullRequestEvent struct {
	Action       PullRequestAction   `json:"action"`       // opened/synchronize/reopened/closed
	Number       int                 `json:"number"`       // PR number; slug prefix `pr-{N}-`
	PullRequest  PullRequestPayload  `json:"pull_request"` // head SHA + ref + state + head repo
	Repository   PushRepository      `json:"repository"`   // base repo (for the binding lookup)
	Installation InstallationPayload `json:"installation"`
	Sender       SenderPayload       `json:"sender"`

	// Set after resolving an approved repository preview target.
	requireRepositoryIdentity bool
}

// PullRequestPayload holds the fields githubd reads off the
// pull_request object. State is the lifecycle ("open"/"closed")
// and is what the closed→stale→torn_down state machine keys off.
//
// HeadSHA is the commit SHA at the tip of the PR branch; this is
// the value we send to the source-ref deploy path. HeadRef is the
// branch name (e.g. "feat/foo") — useful for the dashboard.
// Head.Repo.FullName is what the fork detector compares against
// Repository.FullName.
type PullRequestPayload struct {
	Merged         bool               `json:"merged"`
	MergeCommitSHA string             `json:"merge_commit_sha"`
	State          string             `json:"state"` // "open" or "closed"
	HeadSHA        string             `json:"head_sha"`
	HeadRef        string             `json:"head_ref"` // branch name
	Head           PullRequestHeadRef `json:"head"`
	// Base is the branch the PR merges into; it selects the binding when a
	// repository binds apps on several production branches.
	Base PullRequestBaseRef `json:"base"`
	// Draft and User (the PR's author, not the event sender) let a project
	// skip draft and bot pull requests (ADR-20261030070000).
	Draft bool            `json:"draft"`
	User  PullRequestUser `json:"user"`
}

// PullRequestUser is the PR author. GitHub types bot accounts
// (dependabot[bot], renovate[bot]) as "Bot".
type PullRequestUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// OpenedByBot reports whether a bot account opened the pull request.
func (p PullRequestPayload) OpenedByBot() bool {
	return strings.EqualFold(p.User.Type, "Bot")
}

// PullRequestBaseRef carries the base side of a PR.
type PullRequestBaseRef struct {
	Ref string `json:"ref"` // branch name
}

// PullRequestHeadRef carries the head side of a PR — used to
// detect forks (D3). GitHub emits a `head` object with both
// `ref` (branch name, duplicated for convenience) and `repo`
// (the head repo identity).
type PullRequestHeadRef struct {
	Ref  string              `json:"ref"`  // branch name (duplicated)
	SHA  string              `json:"sha"`  // commit SHA (duplicated)
	Repo PullRequestHeadRepo `json:"repo"` // head repo identity
}

// PullRequestHeadRepo is the head-side repo identity. Compared
// against PullRequestEvent.Repository.FullName (the base repo) by
// IsFork. Same-named forks in different orgs are correctly
// flagged because GitHub tags them with different full_names.
type PullRequestHeadRepo struct {
	FullName string `json:"full_name"`
}

// InstallationPayload is the GitHub App install identity —
// githubd reads installation.id to mint install tokens.
type InstallationPayload struct {
	ID int64 `json:"id"`
}

// SenderPayload is the GitHub login who triggered the event.
// Captured for the dashboard's audit log; never trusted for auth.
type SenderPayload struct {
	Login string `json:"login"`
}

// HeadRepoFullName returns the head repository's full_name. Used
// by IsFork. Returns "" when the JSON omits the field (which can
// happen if GitHub deletes the head repo after a long close).
func (ev *PullRequestEvent) HeadRepoFullName() string {
	return ev.PullRequest.Head.Repo.FullName
}

// IsFork reports whether the PR head repo is a fork of the base
// repo. Fork PRs are refused per ADR-094 D3 — the webhook handler
// short-circuits with a neutral Check Run and never provisions an
// app row.
func (ev *PullRequestEvent) IsFork() bool {
	head := ev.HeadRepoFullName()
	if head == "" {
		// GitHub sends head.repo null when the head repository was
		// deleted, which is a deleted fork: refuse it rather than build
		// code nobody can trace back to a repository (bug hunt 2026-10-28
		// B27).
		return true
	}
	return head != ev.Repository.FullName
}

// IsForkOfMissingBase reports whether the head repo's full_name
// is non-empty AND the base repo's full_name is empty. That's
// the malformed-payload case the decoder can't catch from the
// fork comparison alone (it'd look like a fork of "").
func (ev *PullRequestEvent) IsForkOfMissingBase() bool {
	return ev.HeadRepoFullName() != "" && ev.Repository.FullName == ""
}

// PushEvent is the subset of the GitHub push webhook githubd parses
// to decide if the push lands on a bound app's branch.
//
// Decoded from the raw request body inside
// (Service).onPush. We deliberately skip the dozens of fields
// GitHub attaches (pusher, organization, sender) — they're audit
// signal only and end up in slog if requested.
type PushEvent struct {
	Ref          string              `json:"ref"`        // "refs/heads/main"
	Before       string              `json:"before"`     // commit SHA the branch was at before the push; empty for the first push on a branch (0000...0000)
	After        string              `json:"after"`      // commit SHA the head now points at; DecodePush peels an annotated tag to the commit it tags
	Created      bool                `json:"created"`    // true when this push created the ref
	Deleted      bool                `json:"deleted"`    // true when GitHub deletes a branch or tag
	Forced       bool                `json:"forced"`     // true when the ref was force-updated
	Repository   PushRepository      `json:"repository"` // repo identity
	Installation InstallationPayload `json:"installation"`
	Pusher       PushPusher          `json:"pusher"` // optional audit
	HeadCommit   PushCommit          `json:"head_commit"`
	Commits      []PushCommit        `json:"commits"`
}

// PushCommit is the commit subset used by deploy trigger policy. For a tag
// push, head_commit is the commit the tag points at.
type PushCommit struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// DeploySkipMarker returns the first supported commit marker, if any.
// GitHub includes both head_commit and commits in push payloads depending on
// the delivery shape, so inspect both and keep the policy case-insensitive.
func (ev PushEvent) DeploySkipMarker() string {
	for _, commit := range append([]PushCommit{ev.HeadCommit}, ev.Commits...) {
		message := strings.ToLower(commit.Message)
		if strings.Contains(message, "[skip deploy]") {
			return "[skip deploy]"
		}
		if strings.Contains(message, "[deploy skip]") {
			return "[deploy skip]"
		}
	}
	return ""
}

// PushRepository is the bits of `repository` the dispatch logic
// needs to look up the binding. FullName is the canonical
// "owner/name" handle used in the app bindings table.
type PushRepository struct {
	ID       int64               `json:"id"`
	FullName string              `json:"full_name"`
	Name     string              `json:"name"`
	HTMLURL  string              `json:"html_url"`
	Owner    PushRepositoryOwner `json:"owner"`
	// DefaultBranch is the binding key used for tag deployments. A tag
	// has no branch of its own, so githubd resolves it against the
	// repository's configured default production branch.
	DefaultBranch string `json:"default_branch"`
}

// PushRepositoryOwner is the repository owner identity used to reconstruct
// the previous full name in GitHub repository rename events.
type PushRepositoryOwner struct {
	Login string `json:"login"`
}

// PushPusher is the actor who triggered the push. Captured for the
// dashboard's audit log; never trusted for auth.
type PushPusher struct {
	Name string `json:"name"`
}

// DecodePush parses a raw GitHub push body into a PushEvent. The
// caller is responsible for verifying the signature BEFORE
// decoding; DecodePush only surfaces parse errors.
func DecodePush(body []byte) (PushEvent, error) {
	var ev PushEvent
	if len(body) == 0 {
		return ev, errors.New("githubd: empty push body")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, err
	}
	if ev.Ref == "" || ev.After == "" || ev.Repository.FullName == "" {
		return ev, errors.New("githubd: push missing required fields (ref/after/repository.full_name)")
	}
	// An annotated tag's push names the tag object in `after`, and its
	// head_commit is the commit the tag points at. A release deploys that
	// commit: the source fetch, the Check Runs and the branch-head match that
	// picks an app-bound tag's branch all need it.
	if strings.HasPrefix(ev.Ref, "refs/tags/") && !ev.Deleted && isCanonicalCommitSHA(ev.HeadCommit.ID) {
		ev.After = ev.HeadCommit.ID
	}
	return ev, nil
}

// DecodePullRequest parses a raw GitHub pull_request body into a
// PullRequestEvent. The caller is responsible for verifying the
// signature BEFORE decoding; DecodePullRequest only surfaces parse
// errors.
//
// Validation:
//   - body must be non-empty
//   - action must be one of the four preview actions (D1)
//   - number must be > 0
//   - pull_request.head.sha (or head_sha) must be a 40-char hex SHA
//   - pull_request.state must be "open" or "closed"
//   - repository.full_name must be non-empty (the base repo)
//
// The decoder does NOT reject fork PRs — that's a downstream
// policy decision in handlePullRequest (D3). Missing head.repo
// is tolerated (treated as "not a fork" by IsFork).
func DecodePullRequest(body []byte) (PullRequestEvent, error) {
	var ev PullRequestEvent
	if len(body) == 0 {
		return ev, errors.New("githubd: empty pull_request body")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, err
	}
	// GitHub sends the head commit and branch only inside
	// pull_request.head; the flat head_sha/head_ref fields are this
	// package's own shape. Without this every real PR event was refused.
	if ev.PullRequest.HeadSHA == "" {
		ev.PullRequest.HeadSHA = ev.PullRequest.Head.SHA
	}
	if ev.PullRequest.HeadRef == "" {
		ev.PullRequest.HeadRef = ev.PullRequest.Head.Ref
	}
	if !ev.Action.IsPreviewAction() {
		return ev, fmt.Errorf("%w: %s", ErrPullRequestActionIgnored, ev.Action)
	}
	if ev.Number <= 0 {
		return ev, errors.New("githubd: pull_request number must be > 0")
	}
	if len(ev.PullRequest.HeadSHA) != 40 {
		return ev, errors.New("githubd: pull_request.head_sha must be a 40-char SHA")
	}
	if ev.PullRequest.State != "open" && ev.PullRequest.State != "closed" {
		return ev, errors.New("githubd: pull_request.state must be open or closed: " + ev.PullRequest.State)
	}
	if ev.Repository.FullName == "" {
		return ev, errors.New("githubd: pull_request missing repository.full_name (base repo)")
	}
	if ev.Installation.ID == 0 {
		return ev, errors.New("githubd: pull_request missing installation.id")
	}
	return ev, nil
}

// InstallationEvent is the subset of an installation webhook needed for
// access revocation. GitHub sends deleted and suspend actions when the App
// loses access; both must be treated as a hard revoke locally.
type InstallationEvent struct {
	Action       string              `json:"action"`
	Installation InstallationPayload `json:"installation"`
	Sender       SenderPayload       `json:"sender"`
}

func DecodeInstallation(body []byte) (InstallationEvent, error) {
	var ev InstallationEvent
	if len(body) == 0 {
		return ev, errors.New("githubd: empty installation body")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, err
	}
	if ev.Installation.ID <= 0 {
		return ev, errors.New("githubd: installation missing installation.id")
	}
	if ev.Action == "" {
		return ev, errors.New("githubd: installation missing action")
	}
	return ev, nil
}

// InstallationTargetEvent reports a change to the user or organization an
// installation belongs to. GitHub sends it without a subscription; the only
// action is "renamed", with the old login in changes.login.from.
type InstallationTargetEvent struct {
	Action       string              `json:"action"`
	Installation InstallationPayload `json:"installation"`
	Account      struct {
		Login string `json:"login"`
	} `json:"account"`
	Changes struct {
		Login struct {
			From string `json:"from"`
		} `json:"login"`
	} `json:"changes"`
	TargetType string `json:"target_type"`
}

func DecodeInstallationTarget(body []byte) (InstallationTargetEvent, error) {
	var ev InstallationTargetEvent
	if len(body) == 0 {
		return ev, errors.New("githubd: empty installation_target body")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, err
	}
	if ev.Installation.ID <= 0 {
		return ev, errors.New("githubd: installation_target missing installation.id")
	}
	if ev.Action == "" {
		return ev, errors.New("githubd: installation_target missing action")
	}
	return ev, nil
}

// InstallationRepositoriesEvent reports repositories added to or removed
// from an installation. Added repositories require no local mutation; removed
// repositories must stop future deploys immediately.
type InstallationRepositoriesEvent struct {
	Action              string              `json:"action"`
	Installation        InstallationPayload `json:"installation"`
	RepositoriesAdded   []PushRepository    `json:"repositories_added"`
	RepositoriesRemoved []PushRepository    `json:"repositories_removed"`
	Sender              SenderPayload       `json:"sender"`
}

func DecodeInstallationRepositories(body []byte) (InstallationRepositoriesEvent, error) {
	var ev InstallationRepositoriesEvent
	if len(body) == 0 {
		return ev, errors.New("githubd: empty installation_repositories body")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, err
	}
	if ev.Installation.ID <= 0 {
		return ev, errors.New("githubd: installation_repositories missing installation.id")
	}
	if ev.Action == "" {
		return ev, errors.New("githubd: installation_repositories missing action")
	}
	return ev, nil
}

// RepositoryEvent covers repository lifecycle notifications emitted to GitHub
// Apps. A deleted or archived repository is detached; a rename updates the
// binding so future pushes continue to resolve.
type RepositoryEvent struct {
	Action       string              `json:"action"`
	Repository   PushRepository      `json:"repository"`
	Installation InstallationPayload `json:"installation"`
	Changes      RepositoryChanges   `json:"changes"`
	Sender       SenderPayload       `json:"sender"`
}

type RepositoryChanges struct {
	Repository RepositoryNameChange  `json:"repository"`
	Owner      RepositoryOwnerChange `json:"owner"`
}

type RepositoryNameChange struct {
	Name RepositoryNameFrom `json:"name"`
}

type RepositoryNameFrom struct {
	From string `json:"from"`
}

type RepositoryOwnerChange struct {
	From RepositoryPreviousOwner `json:"from"`
}

// RepositoryPreviousOwner is changes.owner.from of a transferred
// repository. GitHub nests the previous owner one level deeper, as user or
// organization; reading a login directly under from always found it empty,
// so a transfer never moved its binding (bug hunt 2026-10-28 B28). Login is
// kept as a fallback for older fixtures.
type RepositoryPreviousOwner struct {
	Login        string              `json:"login"`
	User         PushRepositoryOwner `json:"user"`
	Organization PushRepositoryOwner `json:"organization"`
}

// PreviousLogin returns the previous owner's login, or "".
func (o RepositoryPreviousOwner) PreviousLogin() string {
	for _, login := range []string{o.User.Login, o.Organization.Login, o.Login} {
		if login != "" {
			return login
		}
	}
	return ""
}

func DecodeRepository(body []byte) (RepositoryEvent, error) {
	var ev RepositoryEvent
	if len(body) == 0 {
		return ev, errors.New("githubd: empty repository body")
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return ev, err
	}
	if ev.Installation.ID <= 0 {
		return ev, errors.New("githubd: repository missing installation.id")
	}
	if ev.Action == "" {
		return ev, errors.New("githubd: repository missing action")
	}
	if ev.Repository.FullName == "" {
		return ev, errors.New("githubd: repository missing repository.full_name")
	}
	return ev, nil
}
