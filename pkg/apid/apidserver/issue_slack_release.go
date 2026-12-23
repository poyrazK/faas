package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// issueSlackCapability is native Slack for Issues: the workspace install,
// Slack routing, interactions and team Slack delivery. It split from
// issue-trackers, which keeps GitHub and Linear (ADR-20261218081654).
const issueSlackCapability = "issue-slack"

// isIssueSlackSetting reports whether a tracker-notifications form action
// configures native Slack. Reminders and escalation are channel-neutral and
// stay with issue-trackers.
func isIssueSlackSetting(kind string) bool {
	return strings.HasPrefix(kind, "slack_") || kind == "application_slack"
}

// issueSlackSettingRefused answers a Slack form action while issue-slack is
// off for the account, and reports whether it did.
func (s *server) issueSlackSettingRefused(w http.ResponseWriter, kind string, acct state.Account, app state.App) bool {
	if !isIssueSlackSetting(kind) || s.capabilityEnabledFor(issueSlackCapability, acct, app) {
		return false
	}
	api.WriteProblem(w, api.ErrCapabilityNotReleased("Slack for Issues", s.capGate.Name(issueSlackCapability)))
	return true
}

// issueSlackDeliveryReleased decides one queued team Slack delivery by its
// app owner's issue-slack capability. A deleted app cancels the delivery; a
// failed read retries it.
func (s *server) issueSlackDeliveryReleased(ctx context.Context, c state.IssueSlackClaim) (bool, error) {
	if s.capGate == nil {
		return true, nil
	}
	app, err := s.store.AppByID(ctx, c.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("issue slack release: app: %w", err)
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("issue slack release: account: %w", err)
	}
	return s.capabilityEnabledFor(issueSlackCapability, acct, app), nil
}
