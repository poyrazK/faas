package apidserver

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ADR-20261214155209 amendment 1, slice 2: what sandbox running time
// costs, on the session's usage, the month's usage pages and statements,
// and the email that announces the live date.

// sandboxNoticeInterval is how often the billing notice pass runs: it
// scans recent sandbox use, so it runs less often than the 30 s sweep.
const sandboxNoticeInterval = 10 * time.Minute

// sandboxBillingStore is the sandbox store's billing part.
type sandboxBillingStore interface {
	SandboxRunningMonth(ctx context.Context, accountID string, month time.Time) (agentstore.SandboxRunningMonth, error)
	SandboxSessionsAmong(ctx context.Context, accountID string, ids []string) (map[string]bool, error)
	DueSandboxRunningBillingNotices(ctx context.Context, liveDate time.Time, recentDays, batch int) ([]string, error)
	RecordSandboxRunningBillingNotice(ctx context.Context, accountID string, liveDate time.Time, mailID string) (bool, error)
}

// sandboxRunningBillingModeNow is the mode in effect; off without config.
func (s *server) sandboxRunningBillingModeNow() api.SandboxRunningBillingMode {
	if s.runtimeConfig == nil {
		return api.SandboxRunningBillingOff
	}
	return s.runtimeConfig.sandboxRunningBillingMode()
}

// sandboxUsageCharge prices a session's billed MB-seconds as the month's
// newest use: the part past the month's allowance bills as overage. In off
// and shadow the session is not in the month's usage yet, so it is added
// to price what it would cost.
func (s *server) sandboxUsageCharge(ctx context.Context, acct state.Account, mbSeconds int64) (api.SandboxUsageCharge, error) {
	mode := s.sandboxRunningBillingModeNow()
	out := api.SandboxUsageCharge{RateMillicentsPerGBHour: api.OverageMillicentsPerGBHour, Basis: api.SandboxUsageChargeIncluded,
		Billed: mode == api.SandboxRunningBillingLive}
	if mbSeconds <= 0 {
		return out, nil
	}
	now := time.Now().UTC()
	rows, err := s.store.UsageByMonth(ctx, acct.ID, now)
	if err != nil {
		return out, fmt.Errorf("sandbox usage charge: month usage: %w", err)
	}
	var month int64
	for _, u := range rows {
		month += u.MBSeconds
	}
	if mode != api.SandboxRunningBillingLive {
		month += mbSeconds
	}
	compute, err := billing.ComputeOverageForMonth(ctx, s.store, acct, now, now, month)
	if err != nil {
		return out, fmt.Errorf("sandbox usage charge: %w", err)
	}
	if over := min(mbSeconds, compute.BilledMBSeconds); over > 0 {
		out.Basis = api.SandboxUsageChargeOverage
		out.AmountMillicents = api.OverageMillicentsForBillableMBSeconds(over)
	}
	return out, nil
}

// sandboxUsageSummary is the month's sandbox line on the usage summary;
// nil while there is nothing to show or no sandbox store.
func (s *server) sandboxUsageSummary(ctx context.Context, acct state.Account, month time.Time) (*api.SandboxUsageSummaryResponse, error) {
	if s.sandboxBilling == nil {
		return nil, nil
	}
	m, err := s.sandboxBilling.SandboxRunningMonth(ctx, acct.ID, month)
	if err != nil {
		return nil, err
	}
	if m.BilledMBSeconds == 0 && m.ShadowMBSeconds == 0 {
		return nil, nil
	}
	return &api.SandboxUsageSummaryResponse{BillingMode: string(s.sandboxRunningBillingModeNow()), Sessions: m.Sessions,
		GBHours: meter.GBHours(m.BilledMBSeconds), ShadowGBHours: meter.GBHours(m.ShadowMBSeconds)}, nil
}

// labelSandboxUsageRows marks the usage rows that are sandbox sessions, so
// a list does not show them as unnamed apps. Rows already named stay.
func (s *server) labelSandboxUsageRows(ctx context.Context, accountID string, rows []api.UsageResponse) {
	if s.sandboxBilling == nil {
		return
	}
	var ids []string
	for _, r := range rows {
		if r.AppSlug == "" {
			ids = append(ids, r.AppID)
		}
	}
	if len(ids) == 0 {
		return
	}
	sessions, err := s.sandboxBilling.SandboxSessionsAmong(ctx, accountID, ids)
	if err != nil {
		s.log.Warn("usage.sandbox_labels", "err", err)
		return
	}
	for i := range rows {
		if rows[i].AppSlug == "" && sessions[rows[i].AppID] {
			rows[i].Kind = api.UsageKindSandbox
		}
	}
}

// mailSandboxRunningBillingNotices sends the live-date notice to accounts
// with recent sandbox use while billing is in shadow and the live date is
// at least api.SandboxRunningBillingNoticeDays away. Each account gets it
// once per date: send first, then record, so a failed record re-sends
// under the same provider idempotency key.
func (s *server) mailSandboxRunningBillingNotices(ctx context.Context) {
	if s.sandboxBilling == nil || s.mailer == nil || s.runtimeConfig == nil ||
		s.sandboxRunningBillingModeNow() != api.SandboxRunningBillingShadow {
		return
	}
	liveDate, ok := s.runtimeConfig.sandboxRunningBillingLiveDate()
	now := time.Now()
	if !ok || liveDate.Sub(now) < api.SandboxRunningBillingNoticeDays*24*time.Hour {
		return
	}
	if last := s.sandboxNoticeAt.Load(); last != 0 && now.Sub(time.Unix(0, last)) < sandboxNoticeInterval {
		return
	}
	s.sandboxNoticeAt.Store(now.UnixNano())
	due, err := s.sandboxBilling.DueSandboxRunningBillingNotices(ctx, liveDate, api.SandboxRunningBillingNoticeRecentDays,
		api.SandboxRunningBillingNoticeBatch)
	if err != nil {
		s.log.Warn("sandbox_billing_notice.due", "err", err)
		return
	}
	for _, accountID := range due {
		if err := s.mailSandboxRunningBillingNotice(ctx, accountID, liveDate); err != nil {
			s.log.Warn("sandbox_billing_notice.send", "account_id", accountID, "err", err)
		}
	}
}

// mailSandboxRunningBillingNotice mails one account. An account there is
// nobody to mail is recorded without an email, so it is not picked again.
func (s *server) mailSandboxRunningBillingNotice(ctx context.Context, accountID string, liveDate time.Time) error {
	day := liveDate.UTC().Format(time.DateOnly)
	mailID, key := noticeMailID("sandbox_running_billing_notice", accountID, day)
	record := func(ctx context.Context) (bool, error) {
		return s.sandboxBilling.RecordSandboxRunningBillingNotice(ctx, accountID, liveDate, mailID)
	}
	acct, ok, err := s.managedPostgresNoticeRecipient(ctx, accountID)
	if err != nil {
		return err
	}
	if !ok {
		_, err := record(ctx)
		return err
	}
	subject, body, ok := mail.SandboxRunningBillingNoticeBodyV1(acct.Email, mail.SandboxRunningBillingNotice{LiveDate: liveDate, Plan: acct.Plan})
	if !ok {
		return fmt.Errorf("sandbox billing notice: render for plan %q failed", acct.Plan)
	}
	return s.sendThenLink(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body, MessageID: key}, record)
}
