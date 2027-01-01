package agents

// What sandbox sessions send to the internet, its limit, and the account's
// notice of refused connections (ADR-20270101090000).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// sandboxAlertReasons are the refusals that say a session tried something it
// may not reach. A connection limit or a budget says only that it was busy.
var sandboxAlertReasons = []string{"policy", "platform", "no_hostname", "request_rule"}

// RecordSandboxUpload records what the node counted session id sending to
// the internet, and whether its limit refuses more, while this replica holds
// the session's lease.
func (s *Store) RecordSandboxUpload(ctx context.Context, id, token string, sentBytes int64, reached bool, now time.Time) error {
	n, err := s.q.RecordSandboxUpload(ctx, s.pool, sqlc.RecordSandboxUploadParams{SessionID: id, LeaseToken: token,
		SentBytes: max(sentBytes, 0), Reached: reached, Now: pgTime(now)})
	return fenced(n, err, "record sandbox upload")
}

// alertRefusals publishes sandbox.connections_refused once the session was
// refused as often as its account wants to hear of.
func (s *Store) alertRefusals(ctx context.Context, id, token string, now time.Time) error {
	window := time.Duration(api.SandboxRefusalAlertWindowSec) * time.Second
	_, err := s.q.AlertSandboxRefusals(ctx, s.pool, sqlc.AlertSandboxRefusalsParams{SessionID: id, LeaseToken: token,
		WindowStart: pgTime(now.Add(-window)), WindowS: int32(api.SandboxRefusalAlertWindowSec), //nolint:gosec // G115: a small constant.
		QuietSince: pgTime(now.Add(-time.Duration(api.SandboxRefusalAlertEverySec) * time.Second)), Reasons: sandboxAlertReasons,
		MaxHosts: int32(api.SandboxRefusalAlertHostsMax), DefaultRefusals: int32(api.SandboxRefusalAlertDefault), Now: pgTime(now)}) //nolint:gosec // G115: small constants.
	if err != nil {
		return fmt.Errorf("alert session refusals: %w", err)
	}
	return nil
}

// SandboxNetworkAlerts is how many refused connections the account wants to
// hear of; 0 is off.
func (s *Store) SandboxNetworkAlerts(ctx context.Context, accountID string) (int, error) {
	n, err := s.q.GetSandboxNetworkAlerts(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.SandboxRefusalAlertDefault, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read sandbox network alerts: %w", err)
	}
	return int(n), nil
}

// PutSandboxNetworkAlerts sets it.
func (s *Store) PutSandboxNetworkAlerts(ctx context.Context, accountID string, refusals int) error {
	if err := s.q.PutSandboxNetworkAlerts(ctx, s.pool, sqlc.PutSandboxNetworkAlertsParams{AccountID: accountID,
		Refusals: int32(refusals)}); err != nil { //nolint:gosec // G115: apid bounds it by SandboxRefusalAlertMax.
		return fmt.Errorf("put sandbox network alerts: %w", err)
	}
	return nil
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
