package agents

// Browser challenges (ADR-20261202083459 §3): an action that ends on a
// CAPTCHA asks a person to solve it in the live view. agentd records the
// challenge, at most once per session per interval; meterd emails the
// account and records the outcome.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Browser challenge notification outcomes, as the table's check has them.
const (
	BrowserChallengeSent    = "sent"
	BrowserChallengeSkipped = "skipped"
)

// Challenge kinds, as the table's check has them: a browser's CAPTCHA, a
// desktop agent's help request (ADR-20261124075005 amendment 27 §1), or a
// browser agent's (ADR-20261202083459 amendment 1).
const (
	ChallengeKindCaptcha     = "captcha"
	ChallengeKindDesktopHelp = "desktop_help"
	ChallengeKindBrowserHelp = "browser_help"
)

// BrowserChallenge is a challenge waiting to be delivered.
type BrowserChallenge struct {
	// Kind is one of the ChallengeKind constants; Reason is a help
	// request's reason word.
	Kind       string
	Reason     string
	ID         string
	AccountID  string
	SandboxID  string
	Provider   string
	PageOrigin string
	Attempts   int
	CreatedAt  time.Time
	// ChannelsNotified is set once meterd sent the challenge to the
	// account's bound notification channels, and ChannelsDelivered when one
	// of them took it.
	ChannelsNotified  bool
	ChannelsDelivered bool
}

// RecordSandboxBrowserChallenge records that a session's action reached a
// challenge, under the session's lease. It reports false when the session
// already asked within interval, or its lease is gone.
func (s *Store) RecordSandboxBrowserChallenge(ctx context.Context, sandboxID, token, provider, pageOrigin string, interval time.Duration) (bool, error) {
	n, err := s.q.RecordSandboxBrowserChallenge(ctx, s.pool, sqlc.RecordSandboxBrowserChallengeParams{Provider: provider,
		PageOrigin: pageOrigin, SandboxID: sandboxID, LeaseToken: token, IntervalSec: int32(interval / time.Second)})
	if err != nil {
		return false, fmt.Errorf("record sandbox browser challenge: %w", err)
	}
	return n == 1, nil
}

// RecordSandboxDesktopHelp records that a desktop session's agent asked a
// person for help (ADR-20261124075005 amendment 27 §1), under the session's
// lease. It reports false when the session already asked within interval,
// unless a hosted run is acting on it, or its lease is gone.
func (s *Store) RecordSandboxDesktopHelp(ctx context.Context, sandboxID, token, reason, pageOrigin string, interval time.Duration) (bool, error) {
	n, err := s.q.RecordSandboxDesktopHelp(ctx, s.pool, sqlc.RecordSandboxDesktopHelpParams{PageOrigin: pageOrigin, Reason: reason,
		SandboxID: sandboxID, LeaseToken: token, IntervalSec: int32(interval / time.Second)})
	if err != nil {
		return false, fmt.Errorf("record sandbox desktop help: %w", err)
	}
	return n == 1, nil
}

// RecordSandboxBrowserHelp records that a browser session's agent asked a
// person for help (ADR-20261202083459 amendment 1), under the session's
// lease. It reports false when the session already asked within interval,
// or its lease is gone. An alerted CAPTCHA counts as asked for reason
// captcha.
func (s *Store) RecordSandboxBrowserHelp(ctx context.Context, sandboxID, token, reason, pageOrigin string, interval time.Duration) (bool, error) {
	n, err := s.q.RecordSandboxBrowserHelp(ctx, s.pool, sqlc.RecordSandboxBrowserHelpParams{PageOrigin: pageOrigin, Reason: reason,
		SandboxID: sandboxID, LeaseToken: token, IntervalSec: int32(interval / time.Second),
		RunAlertSec: int32(api.SandboxBrowserRunCaptchaAlertSec)})
	if err != nil {
		return false, fmt.Errorf("record sandbox browser help: %w", err)
	}
	return n == 1, nil
}

// ClaimSandboxBrowserChallenges leases up to limit due challenges for lease.
func (s *Store) ClaimSandboxBrowserChallenges(ctx context.Context, limit int, lease time.Duration) ([]BrowserChallenge, error) {
	rows, err := s.q.ClaimSandboxBrowserChallenges(ctx, s.pool, sqlc.ClaimSandboxBrowserChallengesParams{
		LeaseSec: int32(lease / time.Second), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim sandbox browser challenges: %w", err)
	}
	out := make([]BrowserChallenge, 0, len(rows))
	for _, r := range rows {
		out = append(out, BrowserChallenge{Kind: r.Kind, Reason: r.Reason, ID: r.ID, AccountID: r.AccountID, SandboxID: r.SandboxID, Provider: r.Provider,
			PageOrigin: r.PageOrigin, Attempts: int(r.Attempts), CreatedAt: r.CreatedAt.Time, ChannelsNotified: r.ChannelsNotified,
			ChannelsDelivered: r.ChannelsDelivered})
	}
	return out, nil
}

// FinishSandboxBrowserChallenge records a delivered or skipped challenge.
func (s *Store) FinishSandboxBrowserChallenge(ctx context.Context, id, outcome, reason string) error {
	params := sqlc.FinishSandboxBrowserChallengeParams{ID: id, State: outcome}
	if reason != "" {
		params.LastError = pgtype.Text{String: truncateUTF8(reason, 256), Valid: true}
	}
	if _, err := s.q.FinishSandboxBrowserChallenge(ctx, s.pool, params); err != nil {
		return fmt.Errorf("finish sandbox browser challenge: %w", err)
	}
	return nil
}

// RetrySandboxBrowserChallenge puts a failed delivery back after delay; the
// row fails once maxAttempts deliveries have failed.
func (s *Store) RetrySandboxBrowserChallenge(ctx context.Context, id, reason string, delay time.Duration, maxAttempts int) error {
	if _, err := s.q.RetrySandboxBrowserChallenge(ctx, s.pool, sqlc.RetrySandboxBrowserChallengeParams{ID: id,
		LastError: truncateUTF8(reason, 256), DelaySec: int32(delay / time.Second), MaxAttempts: int32(maxAttempts)}); err != nil {
		return fmt.Errorf("retry sandbox browser challenge: %w", err)
	}
	return nil
}

// MarkSandboxBrowserChallengeChannelsNotified records that a challenge went
// to its channels, so a retried email does not send it to them again.
func (s *Store) MarkSandboxBrowserChallengeChannelsNotified(ctx context.Context, id string, delivered bool) error {
	if err := s.q.MarkSandboxBrowserChallengeChannelsNotified(ctx, s.pool,
		sqlc.MarkSandboxBrowserChallengeChannelsNotifiedParams{ID: id, Delivered: delivered}); err != nil {
		return fmt.Errorf("mark sandbox browser challenge channels: %w", err)
	}
	return nil
}

// SandboxBrowserChallengeChannelIDs is the notification channels an account
// binds to its CAPTCHA alerts (ADR-20261202083459 §3).
func (s *Store) SandboxBrowserChallengeChannelIDs(ctx context.Context, accountID string) ([]string, error) {
	ids, err := s.q.SandboxBrowserChallengeChannelIDs(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list sandbox browser challenge channels: %w", err)
	}
	return ids, nil
}

// SetSandboxBrowserChallengeChannels replaces the account's bound channels
// with channelIDs, each one of the account's own; an empty list unbinds all.
func (s *Store) SetSandboxBrowserChallengeChannels(ctx context.Context, accountID string, channelIDs []string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		if err := s.q.ClearSandboxBrowserChallengeChannels(ctx, tx, accountID); err != nil {
			return fmt.Errorf("clear sandbox browser challenge channels: %w", err)
		}
		for _, id := range channelIDs {
			if err := s.q.AddSandboxBrowserChallengeChannel(ctx, tx, sqlc.AddSandboxBrowserChallengeChannelParams{AccountID: accountID, ChannelID: id}); err != nil {
				return fmt.Errorf("bind sandbox browser challenge channel: %w", err)
			}
		}
		return nil
	})
}

// truncateUTF8 cuts s to at most n bytes on a rune boundary.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
