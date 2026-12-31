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

// missionNotice is a notice of either kind, ready to deliver.
type missionNotice struct {
	missionID, accountID, orgID string
	// key names the notice in every message about it; channelKey is the
	// one its channels dedupe on.
	key, channelKey, rule, subject, body, url string
	waiting, channelsNotified                 bool
	mark                                      func(ctx context.Context, now time.Time) error
	finish                                    func(ctx context.Context, state, lastError string, now time.Time) error
	retry                                     func(ctx context.Context, cause string, next time.Time) error
}

// MissionNotifier delivers mission budget notices, team notices, or both.
type MissionNotifier struct {
	Notices  MissionNotices
	Teams    TeamNotices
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
			n.log().Warn("mission notices: tick failed", "err", err)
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
	var due []missionNotice
	var failures []error
	if n.Notices != nil {
		items, err := n.Notices.ClaimMissionBudgetNotices(ctx, batchSize, lease, n.now())
		if err != nil {
			failures = append(failures, fmt.Errorf("claim mission notices: %w", err))
		}
		for _, item := range items {
			due = append(due, n.budgetNotice(item))
		}
	}
	if n.Teams != nil {
		items, err := n.Teams.ClaimMissionTeamNotices(ctx, batchSize, lease, n.now())
		if err != nil {
			failures = append(failures, fmt.Errorf("claim mission team notices: %w", err))
		}
		for _, item := range items {
			due = append(due, n.teamNotice(item))
		}
	}
	for _, item := range due {
		outcome := n.deliver(ctx, item)
		if n.Outcome != nil {
			n.Outcome(outcome)
		}
	}
	return errors.Join(failures...)
}

func (n *MissionNotifier) budgetNotice(item agentstore.MissionBudgetNotice) missionNotice {
	subject, body := missionMessage(item)
	return missionNotice{missionID: item.MissionID, accountID: item.AccountID, orgID: item.OrgID, url: item.ReviewURL,
		key: fmt.Sprintf("mission-budget-%s-%d", item.MissionID, item.BudgetCents), channelKey: fmt.Sprintf("mission-budget-channel-%s-%d", item.MissionID, item.BudgetCents),
		rule: "Mission " + item.Title + " needs a budget decision", subject: subject, body: body, waiting: item.Waiting, channelsNotified: item.ChannelsNotified,
		mark: func(ctx context.Context, now time.Time) error {
			return n.Notices.MarkMissionBudgetNoticeChannels(ctx, item, now)
		},
		finish: func(ctx context.Context, state, lastError string, now time.Time) error {
			return n.Notices.FinishMissionBudgetNotice(ctx, item, state, lastError, now)
		},
		retry: func(ctx context.Context, cause string, next time.Time) error {
			return n.Notices.RetryMissionBudgetNotice(ctx, item, cause, next, maxAttempts)
		}}
}

func (n *MissionNotifier) deliver(ctx context.Context, item missionNotice) string {
	now := n.now()
	if !item.waiting {
		// Decided, or the mission ended: there is nothing left to do.
		return n.finish(ctx, item, agentstore.MissionNoticeSkipped, "")
	}
	if n.Channels != nil && !item.channelsNotified {
		if chans, err := n.People.NotificationChannelsForAgentApproval(ctx, item.accountID, item.orgID); err != nil {
			n.log().Warn("mission notices: list channels", "mission_id", item.missionID, "err", err)
		} else {
			if len(chans) > 0 {
				n.Channels.SendToChannels(ctx, chans, alertchannels.Message{Event: alertchannels.EventFire,
					RuleName: item.rule, Summary: item.body, DashboardURL: item.url, OccurredAt: now,
					DedupKey: item.key, IdempotencyKey: item.channelKey, Severity: "warning",
					Footer: "You receive this because this channel gets approval requests from agents in a Gregale account. Change it with `gregale mcp approval-channels`."}, now)
			}
			if err := item.mark(ctx, now); err != nil {
				n.log().Warn("mission notices: mark channels", "mission_id", item.missionID, "err", err)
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
		if err := n.Mail.SendEmail(ctx, r.Email, item.subject, item.body, item.key+"-"+r.ID); err != nil {
			return n.retry(ctx, item, err)
		}
	}
	return n.finish(ctx, item, agentstore.MissionNoticeSent, "")
}

// recipients are the owners and admins of the mission's organization, or
// the account without one, with a verified email.
func (n *MissionNotifier) recipients(ctx context.Context, item missionNotice) ([]state.Account, error) {
	ids := []string{item.accountID}
	if item.orgID != "" {
		members, err := n.People.ListOrgMembers(ctx, item.orgID)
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

func (n *MissionNotifier) finish(ctx context.Context, item missionNotice, outcome, reason string) string {
	if err := item.finish(ctx, outcome, reason, n.now()); err != nil {
		n.log().Warn("mission notices: finish", "mission_id", item.missionID, "err", err)
		return OutcomeFailed
	}
	return outcome
}

func (n *MissionNotifier) retry(ctx context.Context, item missionNotice, cause error) string {
	n.log().Warn("mission notices: deliver", "mission_id", item.missionID, "err", cause)
	if err := item.retry(ctx, cause.Error(), n.now().Add(retryDelay)); err != nil {
		n.log().Warn("mission notices: retry", "mission_id", item.missionID, "err", err)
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
