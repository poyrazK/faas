package agents

// ADR-20261218143724 slice 1d (D2): people learn that a mission waits for
// a budget decision. apid's callback worker queues one notice per mission
// and budget; meterd delivers it (agentapprovalnotify.MissionNotifier).
import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Mission budget notice states.
const (
	MissionNoticeSent    = "sent"
	MissionNoticeSkipped = "skipped"
	MissionNoticeFailed  = "failed"
)

// MissionBudgetNotice is a mission waiting for a person to raise its
// budget or cancel it.
type MissionBudgetNotice struct {
	MissionID, AccountID, OrgID, Title, ReviewURL string
	BudgetCents, SpentMillicents                  int64
	Attempts, WaitingCalls                        int
	// Waiting reports that the mission is open and still on this budget;
	// ChannelsNotified that the bound channels already got it.
	Waiting, ChannelsNotified bool
}

// QueueMissionBudgetNotices adds a notice for each open mission whose
// budget is reached or that holds a call waiting on it. reviewBase is the
// review page URL that the mission ID completes.
func (s *Store) QueueMissionBudgetNotices(ctx context.Context, reviewBase string, now time.Time) error {
	return s.q.QueueAgentMissionBudgetNotices(ctx, s.pool, sqlc.QueueAgentMissionBudgetNoticesParams{ReviewBase: reviewBase, AsOf: eventTime(now)})
}

// ClaimMissionBudgetNotices leases up to limit due notices.
func (s *Store) ClaimMissionBudgetNotices(ctx context.Context, limit int, lease time.Duration, now time.Time) ([]MissionBudgetNotice, error) {
	rows, err := s.q.ClaimAgentMissionBudgetNotices(ctx, s.pool, sqlc.ClaimAgentMissionBudgetNoticesParams{AsOf: eventTime(now),
		MaxRows: int32(limit), LeaseUntil: eventTime(now.Add(lease))})
	if err != nil {
		return nil, err
	}
	out := make([]MissionBudgetNotice, 0, len(rows))
	for _, r := range rows {
		n := MissionBudgetNotice{MissionID: r.MissionID.String(), AccountID: r.AccountID.String(), Title: r.Title, ReviewURL: r.ReviewUrl,
			BudgetCents: r.BudgetCents, SpentMillicents: r.SpentMillicents, Attempts: int(r.Attempts), WaitingCalls: int(r.WaitingCalls),
			Waiting: r.Waiting, ChannelsNotified: r.ChannelsNotified}
		if r.OrgID.Valid {
			n.OrgID = r.OrgID.String()
		}
		out = append(out, n)
	}
	return out, nil
}

// MarkMissionBudgetNoticeChannels records that the bound channels got it.
func (s *Store) MarkMissionBudgetNoticeChannels(ctx context.Context, n MissionBudgetNotice, now time.Time) error {
	return s.q.MarkAgentMissionBudgetNoticeChannels(ctx, s.pool, sqlc.MarkAgentMissionBudgetNoticeChannelsParams{At: eventTime(now),
		MissionID: eventID(n.MissionID), BudgetCents: n.BudgetCents})
}

// FinishMissionBudgetNotice records a notice's outcome.
func (s *Store) FinishMissionBudgetNotice(ctx context.Context, n MissionBudgetNotice, state, lastError string, now time.Time) error {
	last := pgtype.Text{String: lastError, Valid: lastError != ""}
	return s.q.FinishAgentMissionBudgetNotice(ctx, s.pool, sqlc.FinishAgentMissionBudgetNoticeParams{State: state, At: eventTime(now),
		LastError: last, MissionID: eventID(n.MissionID), BudgetCents: n.BudgetCents})
}

// RetryMissionBudgetNotice tries a notice again at next; after
// maxAttempts it fails.
func (s *Store) RetryMissionBudgetNotice(ctx context.Context, n MissionBudgetNotice, cause string, next time.Time, maxAttempts int) error {
	if len(cause) > 256 {
		cause = cause[:256]
	}
	return s.q.RetryAgentMissionBudgetNotice(ctx, s.pool, sqlc.RetryAgentMissionBudgetNoticeParams{AvailableAt: eventTime(next),
		LastError: pgtype.Text{String: cause, Valid: true}, MaxAttempts: int32(maxAttempts), MissionID: eventID(n.MissionID), BudgetCents: n.BudgetCents})
}

// MissionOwner answers the account and organization (empty without one) a
// mission belongs to, for the budget review page (slice 1d).
func (s *Store) MissionOwner(ctx context.Context, id string) (accountID, orgID string, err error) {
	r, err := s.q.AgentMissionOwner(ctx, s.pool, eventID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if r.OrgID.Valid {
		orgID = r.OrgID.String()
	}
	return r.AccountID.String(), orgID, nil
}
