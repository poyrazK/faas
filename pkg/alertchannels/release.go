package alertchannels

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/safetext"
)

// Release approval events a channel can receive (ADR-20261020085706).
const (
	EventApprovalRequested = "approval_requested"
	EventApprovalApproved  = "approval_approved"
	EventApprovalRejected  = "approval_rejected"
	EventApprovalExpired   = "approval_expired"

	// Scheduled release outcomes (ADR-20261021152201).
	EventScheduleStarted    = "schedule_started"
	EventScheduleBlocked    = "schedule_blocked"
	EventCacheRefreshFailed = "cache_refresh_failed"
	EventCanaryCacheHeld    = "canary_cache_held"

	// Changes held in a protected project environment (ADR-20261205155648).
	EventEnvironmentChangeRequested = "environment_change_requested"
	EventEnvironmentChangeApproved  = "environment_change_approved"
	EventEnvironmentChangeRejected  = "environment_change_rejected"
	EventEnvironmentChangeExpired   = "environment_change_expired"

	// A release that took over production, with its notes (ADR-20261229180000).
	EventReleaseNotes = "release_notes"
)

// ReleaseNotice is the snapshot apid records for one approval event; meterd
// renders it. ReviewURL opens the approval page, which acts only for a
// signed-in person with access to the app.
type ReleaseNotice struct {
	Event          string `json:"event"`
	App            string `json:"app"`
	DeploymentID   string `json:"deployment_id"`
	Revision       int    `json:"revision,omitempty"`
	DeployedBy     string `json:"deployed_by,omitempty"`
	Commit         string `json:"commit,omitempty"`
	Reason         string `json:"reason,omitempty"`
	Stage          int    `json:"stage,omitempty"`
	TotalStages    int    `json:"total_stages,omitempty"`
	TrafficPercent int    `json:"traffic_percent,omitempty"`
	Approvals      int    `json:"approvals"`
	Required       int    `json:"required"`
	ExpiresAt      string `json:"expires_at,omitempty"`
	Actor          string `json:"actor,omitempty"`
	Comment        string `json:"comment,omitempty"`
	ReviewURL      string `json:"review_url,omitempty"`
	// Changes summarizes the release diff (ADR-20261021101117), such as
	// "new code, 2 config keys".
	Changes string `json:"changes,omitempty"`
	// ReleaseAt, Rollout and Detail describe a scheduled release's start:
	// its time, how its rollout starts, and why it did not start.
	ReleaseAt  string   `json:"release_at,omitempty"`
	Rollout    string   `json:"rollout,omitempty"`
	Detail     string   `json:"detail,omitempty"`
	FailedPath string   `json:"failed_path,omitempty"`
	CachePaths []string `json:"cache_paths,omitempty"`
	// Project and Environment name where a held change waits.
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	// Notes are what the release brought.
	Notes *ReleaseNoticeNotes `json:"notes,omitempty"`
}

// ReleaseNoticeNotes is a bounded form of api.ReleaseNotes.
type ReleaseNoticeNotes struct {
	// Items are pull requests and direct commits, one line each; More counts
	// the ones left out.
	Items   []string `json:"items,omitempty"`
	More    int      `json:"more,omitempty"`
	Removed int      `json:"removed,omitempty"`
	// Unknown says why the commits are missing.
	Unknown string `json:"unknown,omitempty"`
	// Summary was written by an AI model.
	Summary    string `json:"summary,omitempty"`
	CompareURL string `json:"compare_url,omitempty"`
}

// ErrReleaseNoticeKind refuses a channel kind that does not receive release
// approvals: a waiting release is not an incident to page about.
var ErrReleaseNoticeKind = errors.New("alertchannels: PagerDuty channels do not receive release approvals")

// ReleaseMessage wraps a notice for Send.
func ReleaseMessage(n ReleaseNotice, at time.Time) Message {
	return Message{Event: n.Event, AppSlug: n.App, OccurredAt: at, DedupKey: n.DeploymentID, Release: &n}
}

func releaseHeadline(n ReleaseNotice) string {
	release := releaseName(n)
	where := n.App + " in " + n.Environment
	switch n.Event {
	case EventEnvironmentChangeRequested:
		return "Approval needed: " + where
	case EventEnvironmentChangeApproved:
		return "Approved: " + where
	case EventEnvironmentChangeRejected:
		return "Rejected: " + where
	case EventEnvironmentChangeExpired:
		return "Approval timed out: " + where
	case EventApprovalApproved:
		return fmt.Sprintf("Approved: %s of %s", release, n.App)
	case EventApprovalRejected:
		return fmt.Sprintf("Rejected: %s of %s", release, n.App)
	case EventApprovalExpired:
		return fmt.Sprintf("Approval timed out: %s of %s", release, n.App)
	case EventScheduleStarted:
		return fmt.Sprintf("Started: scheduled %s of %s", release, n.App)
	case EventCacheRefreshFailed:
		return fmt.Sprintf("Production cache refresh failed for %s", n.App)
	case EventCanaryCacheHeld:
		return fmt.Sprintf("Cache preparation held %s of %s", release, n.App)
	case EventReleaseNotes:
		return fmt.Sprintf("Released: %s of %s", strings.TrimPrefix(release, "release "), n.App)
	case EventScheduleBlocked:
		return fmt.Sprintf("Did not start: scheduled %s of %s", release, n.App)
	}
	return fmt.Sprintf("Approval needed: %s of %s", release, n.App)
}

func releaseName(n ReleaseNotice) string {
	if n.Revision > 0 {
		return fmt.Sprintf("release v%d", n.Revision)
	}
	return "release " + shortID(n.DeploymentID)
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// releaseLines describes the release, one fact per line, in plain text.
func releaseLines(n ReleaseNotice) []string {
	var lines []string
	switch n.Event {
	case EventEnvironmentChangeRequested:
		lines = append(lines, fmt.Sprintf("A release of %s waits in the protected %s environment of project %s until an owner or admin approves it. It takes no traffic until then.",
			n.App, n.Environment, n.Project))
		if n.ExpiresAt != "" {
			lines = append(lines, "It expires if nobody decides by "+n.ExpiresAt+".")
		}
	case EventEnvironmentChangeApproved:
		lines = append(lines, fmt.Sprintf("Approved by %s; the staged release can now be started.", n.Actor))
	case EventEnvironmentChangeRejected:
		lines = append(lines, fmt.Sprintf("Rejected by %s; the staged release takes no traffic.", n.Actor))
	case EventEnvironmentChangeExpired:
		lines = append(lines, "Nobody decided it in time; the staged release takes no traffic. Deploy again to ask for approval.")
	case EventApprovalApproved:
		lines = append(lines, fmt.Sprintf("Approved by %s (%d of %d); the rollout continues.", n.Actor, n.Approvals, n.Required))
	case EventApprovalRejected:
		lines = append(lines, fmt.Sprintf("Rejected by %s; the rollout was aborted and the previous release serves again.", n.Actor))
	case EventApprovalExpired:
		lines = append(lines, "Nobody approved it in time; the rollout was aborted and the previous release serves again.")
	case EventScheduleStarted:
		lines = append(lines, fmt.Sprintf("Its rollout started at %s: %s.", n.ReleaseAt, n.Rollout))
		if n.Detail != "" {
			lines = append(lines, n.Detail)
		}
	case EventCacheRefreshFailed:
		lines = append(lines, "Deployment "+n.DeploymentID)
		if n.FailedPath != "" {
			lines = append(lines, "Failed route "+n.FailedPath)
		}
		lines = append(lines, "Cache routes "+strings.Join(n.CachePaths, ", "), cacheRefreshFailureReason(n.Reason),
			"Open the receipt to review the failure and retry the group if this deployment still serves production.")
		return lines
	case EventCanaryCacheHeld:
		return []string{
			fmt.Sprintf("This release is serving %d%% of traffic. The previous releases are serving %d%%.", n.TrafficPercent, 100-n.TrafficPercent),
			n.Detail,
			"Open the rollout to retry cache preparation or choose regular refresh for this release.",
		}
	case EventReleaseNotes:
		return releaseNotesLines(n)
	case EventScheduleBlocked:
		lines = append(lines, fmt.Sprintf("It was scheduled for %s and did not start: %s.", n.ReleaseAt, n.Detail),
			"It stays built without traffic. Schedule it again, or promote it by hand.")
	default:
		lines = append(lines, fmt.Sprintf("Waiting for %d more approval(s) (%d of %d) at %d%% traffic, canary stage %d of %d.",
			max(n.Required-n.Approvals, 0), n.Approvals, n.Required, n.TrafficPercent, n.Stage, n.TotalStages))
		if n.ExpiresAt != "" {
			lines = append(lines, "It is aborted if nobody approves by "+n.ExpiresAt+".")
		}
		if n.Changes != "" {
			lines = append(lines, "What changed: "+n.Changes)
		}
	}
	if n.Comment != "" {
		lines = append(lines, "Comment: "+n.Comment)
	}
	if n.DeployedBy != "" {
		lines = append(lines, "Deployed by "+n.DeployedBy)
	}
	if n.Commit != "" {
		lines = append(lines, "Commit "+n.Commit)
	}
	if n.Reason != "" {
		lines = append(lines, "Reason: "+n.Reason)
	}
	return lines
}

func releaseNotesLines(n ReleaseNotice) []string {
	var lines []string
	if notes := n.Notes; notes != nil {
		if notes.Summary != "" {
			lines = append(lines, notes.Summary+" (written by AI from the commit messages)")
		}
		for _, item := range notes.Items {
			lines = append(lines, "• "+item)
		}
		if notes.More > 0 {
			lines = append(lines, fmt.Sprintf("and %d more", notes.More))
		}
		if notes.Removed > 0 {
			lines = append(lines, fmt.Sprintf("%d commit(s) of the earlier release are no longer included.", notes.Removed))
		}
		if notes.Unknown != "" {
			lines = append(lines, "Commits: "+notes.Unknown+".")
		}
	}
	if n.Changes != "" {
		lines = append(lines, "What changed: "+n.Changes)
	}
	if n.DeployedBy != "" {
		lines = append(lines, "Deployed by "+n.DeployedBy)
	}
	if n.Notes != nil && n.Notes.CompareURL != "" {
		lines = append(lines, "Compare: "+n.Notes.CompareURL)
	}
	return lines
}

func cacheRefreshFailureReason(reason string) string {
	switch reason {
	case "expired":
		return "The refresh ran out of time waiting for an eligible instance."
	case "interrupted":
		return "The refresh worker stopped before it confirmed the replacement."
	case "response_ineligible":
		return "The origin did not return a complete cacheable response."
	case "wake_failed":
		return "Gregale could not start an instance for this refresh."
	case "route_unavailable":
		return "Gregale could not use a ready instance for this route."
	case "gateway_unavailable":
		return "Some serving gateways were unavailable for this refresh."
	case "policy_changed":
		return "A cache rule or a recent cache change superseded this refresh."
	case "replacement_unavailable":
		return "The replacement expired before every gateway confirmed it."
	default:
		return "Gregale could not confirm the replacement."
	}
}

// slackEscape keeps customer text from forming Slack links or mentions.
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// reviewLink adds the intended decision to the approval page's URL; a URL
// that is not https is dropped rather than linked.
func reviewLink(review, intent string) string {
	u, err := url.Parse(review)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	if intent != "" {
		q := u.Query()
		q.Set("intent", intent)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

// slackSectionMaxBytes keeps a section under Slack's 3,000 characters.
const slackSectionMaxBytes = 2900

func releaseSlackPayload(n ReleaseNotice) map[string]any {
	icon := map[string]string{EventApprovalRequested: ":hourglass_flowing_sand:", EventApprovalApproved: ":white_check_mark:",
		EventApprovalRejected: ":no_entry:", EventApprovalExpired: ":alarm_clock:", EventScheduleStarted: ":rocket:", EventReleaseNotes: ":package:",
		EventScheduleBlocked: ":warning:", EventCacheRefreshFailed: ":warning:", EventCanaryCacheHeld: ":warning:",
		EventEnvironmentChangeRequested: ":hourglass_flowing_sand:", EventEnvironmentChangeApproved: ":white_check_mark:",
		EventEnvironmentChangeRejected: ":no_entry:", EventEnvironmentChangeExpired: ":alarm_clock:"}[n.Event]
	headline := releaseHeadline(n)
	text := fmt.Sprintf("%s *%s*\n", icon, slackEscape(headline))
	if n.Event == EventReleaseNotes {
		text += slackReleaseNotes(n, slackSectionMaxBytes-len(text))
	} else {
		text += slackLines(releaseLines(n))
	}
	blocks := []map[string]any{{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": text}}}
	if review := reviewLink(n.ReviewURL, ""); review != "" {
		var buttons []map[string]any
		if n.Event == EventApprovalRequested {
			buttons = append(buttons,
				slackButton("Approve", reviewLink(n.ReviewURL, "approve"), "release_approve", "primary"),
				slackButton("Reject", reviewLink(n.ReviewURL, "reject"), "release_reject", "danger"))
		}
		buttons = append(buttons, slackButton("Review in Gregale", review, "release_review", ""))
		blocks = append(blocks, map[string]any{"type": "actions", "elements": buttons})
	}
	return map[string]any{"text": headline, "blocks": blocks}
}

func slackLines(lines []string) string {
	escaped := make([]string, 0, len(lines))
	for _, line := range lines {
		escaped = append(escaped, slackEscape(line))
	}
	return strings.Join(escaped, "\n")
}

// slackReleaseNotes fits the notes in limit bytes. Items are left out first and
// counted, then the summary, so the changes and the compare link stay.
func slackReleaseNotes(n ReleaseNotice, limit int) string {
	text := slackLines(releaseNotesLines(n))
	if n.Notes != nil {
		notes := *n.Notes
		n.Notes = &notes
		for len(text) > limit && len(notes.Items) > 0 {
			notes.Items, notes.More = notes.Items[:len(notes.Items)-1], notes.More+1
			text = slackLines(releaseNotesLines(n))
		}
		if len(text) > limit {
			notes.Summary = ""
			text = slackLines(releaseNotesLines(n))
		}
	}
	if len(text) <= limit {
		return text
	}
	text = safetext.Truncate(text, limit)
	if at := strings.LastIndexByte(text, '&'); at >= 0 && !strings.Contains(text[at:], ";") {
		text = text[:at] // Half of an escaped character.
	}
	return text
}

func slackButton(label, link, actionID, style string) map[string]any {
	b := map[string]any{"type": "button", "text": map[string]any{"type": "plain_text", "text": label}, "url": link, "action_id": actionID}
	if style != "" {
		b["style"] = style
	}
	return b
}

func releaseEmailContent(n ReleaseNotice) (subject, body string) {
	var b strings.Builder
	headline := releaseHeadline(n)
	fmt.Fprintf(&b, "%s\n\n%s\n", headline, strings.Join(releaseLines(n), "\n"))
	if n.Event == EventApprovalRequested {
		if link := reviewLink(n.ReviewURL, "approve"); link != "" {
			fmt.Fprintf(&b, "\nApprove: %s\nReject: %s\n", link, reviewLink(n.ReviewURL, "reject"))
		}
		// ADR-20261020085706 amendment 4: only a signed-in person approves.
		b.WriteString("Approve it signed in to the Gregale dashboard; an API key or token cannot approve a release.\n")
	} else if link := reviewLink(n.ReviewURL, ""); link != "" {
		fmt.Fprintf(&b, "\nReview: %s\n", link)
	}
	switch n.Event {
	case EventCacheRefreshFailed, EventCanaryCacheHeld:
		b.WriteString("\nYou receive this because this app's production cache refresh plan notifies this address.\n")
	case EventScheduleStarted, EventScheduleBlocked:
		b.WriteString("\nYou receive this because this scheduled release notifies this address.\n")
	case EventReleaseNotes:
		fmt.Fprintf(&b, "\nYou receive this because the release notes of %s are sent to this address. Change it with `gregale release notes-delivery --app %s`.\n", n.App, n.App)
	case EventEnvironmentChangeRequested, EventEnvironmentChangeApproved, EventEnvironmentChangeRejected, EventEnvironmentChangeExpired:
		fmt.Fprintf(&b, "\nYou receive this because the %s environment of project %s notifies this address. An owner or admin changes its channels with `gregale environment protect %s %s --notify CHANNEL,...` while it is protected.\n",
			n.Environment, n.Project, n.Project, n.Environment)
	default:
		b.WriteString("\nYou receive this because this app's release approval policy notifies this address. Change it with `gregale approvals require --notify`.\n")
	}
	return "[Gregale] " + headline, b.String()
}
