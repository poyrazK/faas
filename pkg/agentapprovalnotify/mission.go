package agentapprovalnotify

// ADR-20261218143724 slice 1d (D2): a mission whose budget is used up waits
// for a person to raise it or cancel the mission. MissionNotifier tells the
// people who may decide: by email, the owners and admins of the mission's
// organization (the account itself without one), and once to the channels
// bound for agent approvals (ADR-20261107140000 §3).
import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// MissionNotices is the agents store's notice outbox.
type MissionNotices interface {
	ClaimMissionBudgetNotices(ctx context.Context, limit int, lease time.Duration, now time.Time) ([]agentstore.MissionBudgetNotice, error)
	MarkMissionBudgetNoticeChannels(ctx context.Context, n agentstore.MissionBudgetNotice, now time.Time) error
	FinishMissionBudgetNotice(ctx context.Context, n agentstore.MissionBudgetNotice, state, lastError string, now time.Time) error
	RetryMissionBudgetNotice(ctx context.Context, n agentstore.MissionBudgetNotice, cause string, next time.Time, maxAttempts int) error
}

// MissionPeople finds who may decide and where the channels are.
type MissionPeople interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
	ListOrgMembers(ctx context.Context, orgID string) ([]state.OrgMembership, error)
	NotificationChannelsForAgentApproval(ctx context.Context, accountID, orgID string) ([]state.NotificationChannel, error)
}

// MissionNotifier delivers mission budget notices.
type MissionNotifier struct {
	Notices  MissionNotices
	People   MissionPeople
	Mail     Mailer
	Channels ChannelSender
	Log      *slog.Logger
	Now      func() time.Time
	Outcome  func(outcome string)
}

// Run delivers due notices every Interval until ctx ends.
func (n *MissionNotifier) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log().Warn("mission budget notices: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce delivers the notices due now.
func (n *MissionNotifier) RunOnce(ctx context.Context) error {
	due, err := n.Notices.ClaimMissionBudgetNotices(ctx, batchSize, lease, n.now())
	if err != nil {
		return fmt.Errorf("claim mission budget notices: %w", err)
	}
	for _, item := range due {
		outcome := n.deliver(ctx, item)
		if n.Outcome != nil {
			n.Outcome(outcome)
		}
	}
	return nil
}

func (n *MissionNotifier) deliver(ctx context.Context, item agentstore.MissionBudgetNotice) string {
	now := n.now()
	if !item.Waiting {
		// Raised, cancelled or ended: there is nothing left to decide.
		return n.finish(ctx, item, agentstore.MissionNoticeSkipped, "")
	}
	subject, body := missionMessage(item)
	if n.Channels != nil && !item.ChannelsNotified {
		if chans, err := n.People.NotificationChannelsForAgentApproval(ctx, item.AccountID, item.OrgID); err != nil {
			n.log().Warn("mission budget notices: list channels", "mission_id", item.MissionID, "err", err)
		} else {
			if len(chans) > 0 {
				n.Channels.SendToChannels(ctx, chans, alertchannels.Message{Event: alertchannels.EventFire,
					RuleName: "Mission " + item.Title + " needs a budget decision", Summary: body, DashboardURL: item.ReviewURL, OccurredAt: now,
					DedupKey:       fmt.Sprintf("mission-budget-%s-%d", item.MissionID, item.BudgetCents),
					IdempotencyKey: fmt.Sprintf("mission-budget-channel-%s-%d", item.MissionID, item.BudgetCents), Severity: "warning",
					Footer: "You receive this because this channel gets approval requests from agents in a Gregale account. Change it with `gregale mcp approval-channels`."}, now)
			}
			if err := n.Notices.MarkMissionBudgetNoticeChannels(ctx, item, now); err != nil {
				n.log().Warn("mission budget notices: mark channels", "mission_id", item.MissionID, "err", err)
			}
		}
	}
	if n.Mail == nil {
		return n.finish(ctx, item, agentstore.MissionNoticeSent, "")
	}
	recipients, err := n.recipients(ctx, item)
	if err != nil {
		return n.retry(ctx, item, err)
	}
	if len(recipients) == 0 {
		return n.finish(ctx, item, agentstore.MissionNoticeSkipped, "no recipient with a verified email")
	}
	for _, r := range recipients {
		key := fmt.Sprintf("mission-budget-%s-%d-%s", item.MissionID, item.BudgetCents, r.ID)
		if err := n.Mail.SendEmail(ctx, r.Email, subject, body, key); err != nil {
			return n.retry(ctx, item, err)
		}
	}
	return n.finish(ctx, item, agentstore.MissionNoticeSent, "")
}

// recipients are the owners and admins of the mission's organization, or
// the account without one, with a verified email.
func (n *MissionNotifier) recipients(ctx context.Context, item agentstore.MissionBudgetNotice) ([]state.Account, error) {
	ids := []string{item.AccountID}
	if item.OrgID != "" {
		members, err := n.People.ListOrgMembers(ctx, item.OrgID)
		if err != nil {
			return nil, err
		}
		ids = ids[:0]
		for _, m := range members {
			if m.RemovedAt == nil && (m.Role == state.OrgRoleOwner || m.Role == state.OrgRoleAdmin) {
				ids = append(ids, m.AccountID)
			}
		}
	}
	out := make([]state.Account, 0, len(ids))
	for _, id := range ids {
		acct, err := n.People.AccountByID(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if acct.Email != "" && acct.EmailVerified() {
			out = append(out, acct)
		}
	}
	return out, nil
}

func missionMessage(item agentstore.MissionBudgetNotice) (string, string) {
	spent := item.SpentMillicents / api.MillicentsPerCent
	subject := fmt.Sprintf("Agent mission %q reached its budget", item.Title)
	body := fmt.Sprintf("The agent mission %q has used its budget: $%d.%02d spent of $%d.%02d.", item.Title,
		spent/100, spent%100, item.BudgetCents/100, item.BudgetCents%100)
	if item.WaitingCalls > 0 {
		body += fmt.Sprintf(" %d of its agents' calls are waiting.", item.WaitingCalls)
	}
	body += " Raise the budget to let them run, or cancel the mission: " + item.ReviewURL
	return subject, body
}

func (n *MissionNotifier) finish(ctx context.Context, item agentstore.MissionBudgetNotice, outcome, reason string) string {
	if err := n.Notices.FinishMissionBudgetNotice(ctx, item, outcome, reason, n.now()); err != nil {
		n.log().Warn("mission budget notices: finish", "mission_id", item.MissionID, "err", err)
		return OutcomeFailed
	}
	return outcome
}

func (n *MissionNotifier) retry(ctx context.Context, item agentstore.MissionBudgetNotice, cause error) string {
	n.log().Warn("mission budget notices: deliver", "mission_id", item.MissionID, "err", cause)
	if err := n.Notices.RetryMissionBudgetNotice(ctx, item, cause.Error(), n.now().Add(retryDelay), maxAttempts); err != nil {
		n.log().Warn("mission budget notices: retry", "mission_id", item.MissionID, "err", err)
	}
	return OutcomeFailed
}

func (n *MissionNotifier) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

func (n *MissionNotifier) log() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.Default()
}
