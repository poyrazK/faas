package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxRunningMetered is what one billing pass metered.
type SandboxRunningMetered struct {
	Sessions    int64
	MeteredMBMs int64
}

// MeterSandboxRunningUse meters up to batch sessions' billable use not yet
// metered under mode (ADR-20261214155209 amendment 1): off only advances
// each session's cursor, shadow records it as would-have-been-billed, live
// writes usage_minutes rows of meter_kind 'sandbox' scaled by
// api.AgentUsedRAMConversion. Only one caller meters at a time; another
// returns zero.
func (s *Store) MeterSandboxRunningUse(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (SandboxRunningMetered, error) {
	if !mode.Valid() {
		return SandboxRunningMetered{}, fmt.Errorf("meter sandbox running use: mode %q", mode)
	}
	var out SandboxRunningMetered
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockSandboxRunningBilling(ctx, tx)
		if err != nil || !locked {
			return err
		}
		row, err := s.q.MeterSandboxRunningUse(ctx, tx, sqlc.MeterSandboxRunningUseParams{
			Batch: int32(batch), Mode: string(mode), Conversion: api.AgentUsedRAMConversion,
		})
		if err != nil {
			return err
		}
		out = SandboxRunningMetered{Sessions: row.Sessions, MeteredMBMs: row.MeteredMbMs}
		return nil
	})
	if err != nil {
		return SandboxRunningMetered{}, fmt.Errorf("meter sandbox running use: %w", err)
	}
	return out, nil
}

// MeterAgentRunUse meters up to batch hosted agent runs' recorded compute
// under mode (ADR-20261214155209 amendment 3), once per run and into the
// same meter as sandbox sessions: live writes usage_minutes rows of
// meter_kind 'sandbox' keyed by the run's id. It shares the sessions' lock,
// so only one caller meters at a time; another returns zero.
func (s *Store) MeterAgentRunUse(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (SandboxRunningMetered, error) {
	if !mode.Valid() {
		return SandboxRunningMetered{}, fmt.Errorf("meter agent run use: mode %q", mode)
	}
	var out SandboxRunningMetered
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockSandboxRunningBilling(ctx, tx)
		if err != nil || !locked {
			return err
		}
		row, err := s.q.MeterAgentRunUse(ctx, tx, sqlc.MeterAgentRunUseParams{
			Batch: int32(batch), Mode: string(mode), Conversion: api.AgentUsedRAMConversion,
		})
		if err != nil {
			return err
		}
		out = SandboxRunningMetered{Sessions: row.Runs, MeteredMBMs: row.MeteredMbMs}
		return nil
	})
	if err != nil {
		return SandboxRunningMetered{}, fmt.Errorf("meter agent run use: %w", err)
	}
	return out, nil
}

// SandboxRunningMonth is one account's month of sandbox running time: what
// was billed (usage rows of meter_kind 'sandbox', in MB-seconds), the
// sessions those rows came from, and what shadow mode recorded.
type SandboxRunningMonth struct {
	BilledMBSeconds int64
	Sessions        int64
	ShadowMBSeconds int64
}

// SandboxRunningMonth reads the UTC month containing month for accountID.
func (s *Store) SandboxRunningMonth(ctx context.Context, accountID string, month time.Time) (SandboxRunningMonth, error) {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return SandboxRunningMonth{}, fmt.Errorf("sandbox running month: account %q: %w", accountID, err)
	}
	month = month.UTC()
	start := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	row, err := s.q.SandboxRunningMonth(ctx, s.pool, sqlc.SandboxRunningMonthParams{AccountID: pgtype.UUID{Bytes: id, Valid: true},
		MonthStart: pgtype.Timestamptz{Time: start, Valid: true}})
	if err != nil {
		return SandboxRunningMonth{}, fmt.Errorf("sandbox running month: %w", err)
	}
	return SandboxRunningMonth{BilledMBSeconds: row.BilledMbSeconds, Sessions: row.Sessions, ShadowMBSeconds: row.ShadowMbSeconds}, nil
}

// SandboxLabelUse is the billed running time of the sessions sharing one
// label value; Labelled is false for the sessions without the label.
type SandboxLabelUse struct {
	Value     string
	Labelled  bool
	MBSeconds int64
	Sessions  int64
}

// SandboxLabelUses is a window's billed running time by label value, most use
// first. The totals and GroupCount cover groups past the limit too.
type SandboxLabelUses struct {
	MBSeconds, Sessions, GroupCount int64
	Groups                          []SandboxLabelUse
}

// SandboxRunningUseByLabel reads accountID's billed sandbox running time in
// [from, to), grouped by the value of label key, at most limit groups
// (ADR-20261223210000 §3). An empty key puts every session in one group.
func (s *Store) SandboxRunningUseByLabel(ctx context.Context, accountID, key string, from, to time.Time, limit int) (SandboxLabelUses, error) {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return SandboxLabelUses{}, fmt.Errorf("sandbox use by label: account %q: %w", accountID, err)
	}
	rows, err := s.q.SandboxRunningUseByLabel(ctx, s.pool, sqlc.SandboxRunningUseByLabelParams{AccountID: pgtype.UUID{Bytes: id, Valid: true},
		LabelKey: key, FromTime: pgtype.Timestamptz{Time: from, Valid: true}, ToTime: pgtype.Timestamptz{Time: to, Valid: true}, MaxGroups: int32(limit)})
	if err != nil {
		return SandboxLabelUses{}, fmt.Errorf("sandbox use by label: %w", err)
	}
	var out SandboxLabelUses
	for _, r := range rows {
		out.MBSeconds, out.Sessions, out.GroupCount = r.TotalMbSeconds, r.TotalSessions, r.GroupCount
		out.Groups = append(out.Groups, SandboxLabelUse{Value: r.LabelValue, Labelled: r.Labelled, MBSeconds: r.MbSeconds, Sessions: r.Sessions})
	}
	return out, nil
}

// SandboxSessionsAmong returns which of ids are accountID's sandbox
// sessions; ids that are not UUIDs are skipped.
func (s *Store) SandboxSessionsAmong(ctx context.Context, accountID string, ids []string) (map[string]bool, error) {
	acct, err := uuid.Parse(accountID)
	if err != nil {
		return nil, fmt.Errorf("sandbox sessions among: account %q: %w", accountID, err)
	}
	args := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			args = append(args, pgtype.UUID{Bytes: u, Valid: true})
		}
	}
	out := map[string]bool{}
	if len(args) == 0 {
		return out, nil
	}
	rows, err := s.q.SandboxSessionsAmong(ctx, s.pool, sqlc.SandboxSessionsAmongParams{AccountID: pgtype.UUID{Bytes: acct, Valid: true}, Ids: args})
	if err != nil {
		return nil, fmt.Errorf("sandbox sessions among: %w", err)
	}
	for _, r := range rows {
		out[uuid.UUID(r.Bytes).String()] = true
	}
	return out, nil
}

// DueSandboxRunningBillingNotices returns up to batch accounts with sandbox
// use in the last recentDays days not yet sent the notice for liveDate.
func (s *Store) DueSandboxRunningBillingNotices(ctx context.Context, liveDate time.Time, recentDays, batch int) ([]string, error) {
	rows, err := s.q.DueSandboxRunningBillingNotices(ctx, s.pool, sqlc.DueSandboxRunningBillingNoticesParams{RecentDays: int32(recentDays),
		LiveDate: pgtype.Date{Time: liveDate.UTC(), Valid: true}, Batch: int32(batch)})
	if err != nil {
		return nil, fmt.Errorf("due sandbox billing notices: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, uuid.UUID(r.Bytes).String())
	}
	return out, nil
}

// RecordSandboxRunningBillingNotice records that accountID was sent the
// notice for liveDate as mailID; false when it already was.
func (s *Store) RecordSandboxRunningBillingNotice(ctx context.Context, accountID string, liveDate time.Time, mailID string) (bool, error) {
	acct, err := uuid.Parse(accountID)
	if err != nil {
		return false, fmt.Errorf("record sandbox billing notice: account %q: %w", accountID, err)
	}
	mail, err := uuid.Parse(mailID)
	if err != nil {
		return false, fmt.Errorf("record sandbox billing notice: mail %q: %w", mailID, err)
	}
	n, err := s.q.RecordSandboxRunningBillingNotice(ctx, s.pool, sqlc.RecordSandboxRunningBillingNoticeParams{
		AccountID: pgtype.UUID{Bytes: acct, Valid: true}, LiveDate: pgtype.Date{Time: liveDate.UTC(), Valid: true},
		MailID: pgtype.UUID{Bytes: mail, Valid: true}})
	if err != nil {
		return false, fmt.Errorf("record sandbox billing notice: %w", err)
	}
	return n == 1, nil
}
