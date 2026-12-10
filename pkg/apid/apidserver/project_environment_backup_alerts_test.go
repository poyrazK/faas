package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEnvironmentBackupAlertAudience(t *testing.T) {
	const admitted = "11111111-1111-4111-8111-111111111111"
	const unavailable = "22222222-2222-4222-8222-222222222222"
	const org = "33333333-3333-4333-8333-333333333333"
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	key, _ := platformflags.CapabilityFlag(nativePostgresOperationsCapability)
	flags := platformflags.NewSet(map[string]platformflags.Definition{
		key: {Enabled: true, Rules: []platformflags.Rule{{ID: "preview", Accounts: []string{admitted}, Value: &enabled}}},
	})
	s := &server{capGate: capgate.New(catalog, flags.Snapshot)}
	target := state.ProjectEnvironmentBackupAlertTarget{OrganizationID: org, OrganizationSlug: "shared"}
	target.Subjects = []state.ProjectBackupAlertSubject{
		{AccountID: unavailable, Plan: "pro", OwnerEmail: "first@example.test"},
		{AccountID: admitted, Plan: "pro"},
	}
	if monitored, recipient := s.environmentBackupAlertAudience(target); !monitored || recipient != "" {
		t.Fatalf("admin-only rollout yielded monitored=%t, recipient=%q", monitored, recipient)
	}
	target.Subjects[1].OwnerEmail = "second@example.test"
	if monitored, recipient := s.environmentBackupAlertAudience(target); !monitored || recipient != target.Subjects[1].OwnerEmail {
		t.Fatalf("second owner's rollout yielded monitored=%t, recipient=%q", monitored, recipient)
	}
	target.Subjects = target.Subjects[:1]
	if monitored, recipient := s.environmentBackupAlertAudience(target); monitored || recipient != "" {
		t.Fatalf("unavailable rollout yielded monitored=%t, recipient=%q", monitored, recipient)
	}
}

type backupAlertSweepStore struct {
	state.ProjectEnvironmentBackupAlertStore
	results []error
	calls   int
}

func (s *backupAlertSweepStore) EvaluateProjectEnvironmentBackupAlert(context.Context, time.Time, state.ProjectEnvironmentBackupAlertEvaluator) error {
	if s.calls == len(s.results) {
		return state.ErrNotFound
	}
	err := s.results[s.calls]
	s.calls++
	return err
}

func TestSweepEnvironmentBackupAlertsContinuesAfterSettledFailure(t *testing.T) {
	s := &server{log: slog.New(slog.DiscardHandler)}
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"settled timeout", errors.Join(state.ErrProjectEnvironmentBackupAlertCheckFailed, context.DeadlineExceeded), 2},
		{"settled missing evidence", errors.Join(state.ErrProjectEnvironmentBackupAlertCheckFailed, state.ErrNotFound), 2},
		{"queue unavailable", context.DeadlineExceeded, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &backupAlertSweepStore{results: []error{tc.err, nil}}
			s.sweepEnvironmentBackupAlerts(t.Context(), store, time.Now)
			if store.calls != tc.want {
				t.Fatalf("attempted %d evaluations, want %d", store.calls, tc.want)
			}
		})
	}
}

type recoveryAlertIsolationStore struct {
	state.Store // teststorecheck:allow exposes the optional backup alert, email, and webhook interfaces the worker type-asserts
	state.ProjectEnvironmentBackupAlertStore
	environmentStarted, mailClaimed, webhookRelayed chan struct{}
	mailClaimOnce                                   sync.Once
	firstRunPending                                 bool
	waitForMail                                     <-chan struct{}
}

func (s *recoveryAlertIsolationStore) EvaluateProjectEnvironmentBackupAlert(ctx context.Context, _ time.Time, _ state.ProjectEnvironmentBackupAlertEvaluator) error {
	close(s.environmentStarted)
	<-ctx.Done()
	return state.ErrNotFound
}

func (*recoveryAlertIsolationStore) ClaimProjectEnvironmentBackupAlert(context.Context, time.Time) (state.ProjectEnvironmentBackupAlertDelivery, error) {
	return state.ProjectEnvironmentBackupAlertDelivery{}, state.ErrNotFound
}

func (s *recoveryAlertIsolationStore) ClaimProjectBackupScheduleFirstRunNotification(ctx context.Context, _ time.Time) (state.ProjectBackupScheduleFirstRunNotificationDelivery, error) {
	select {
	case <-s.environmentStarted:
		s.mailClaimOnce.Do(func() { close(s.mailClaimed) })
	case <-ctx.Done():
		return state.ProjectBackupScheduleFirstRunNotificationDelivery{}, ctx.Err()
	}
	if s.firstRunPending {
		s.firstRunPending = false
		return state.ProjectBackupScheduleFirstRunNotificationDelivery{Attempts: 1}, nil
	}
	return state.ProjectBackupScheduleFirstRunNotificationDelivery{}, state.ErrNotFound
}

func (*recoveryAlertIsolationStore) ReadProjectBackupScheduleFirstRunNotification(context.Context, state.ProjectBackupScheduleFirstRunNotificationDelivery) (state.ProjectBackupScheduleFirstRunNotice, error) {
	return state.ProjectBackupScheduleFirstRunNotice{
		Subjects: []state.ProjectBackupAlertSubject{{OwnerEmail: "owner@example.test"}},
	}, nil
}

func (*recoveryAlertIsolationStore) SettleProjectBackupScheduleFirstRunNotification(context.Context, state.ProjectBackupScheduleFirstRunNotificationDelivery, api.BackupScheduleFirstRunNotificationStatus, time.Time) error {
	return nil
}

func (s *recoveryAlertIsolationStore) RelayProjectBackupScheduleFirstRunWebhook(ctx context.Context, _ time.Time) error {
	if s.waitForMail != nil {
		select {
		case <-s.waitForMail:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	close(s.webhookRelayed)
	return state.ErrNotFound
}

func (*recoveryAlertIsolationStore) RelayProjectBackupScheduleFirstRunOverdueWebhook(context.Context, time.Time) error {
	return state.ErrNotFound
}

func (*recoveryAlertIsolationStore) RelayProjectBackupScheduleRecoveryWebhook(context.Context, time.Time) error {
	return state.ErrNotFound
}

type recoveryAlertTestMailer struct{ noopMailer }

type blockingRecoveryAlertMailer struct{ started chan struct{} }

func (m blockingRecoveryAlertMailer) Send(ctx context.Context, _ Message) error {
	close(m.started)
	<-ctx.Done()
	return ctx.Err()
}

func TestFirstRunNotificationsProceedDuringEnvironmentBackupEvaluation(t *testing.T) {
	store := &recoveryAlertIsolationStore{
		environmentStarted: make(chan struct{}), mailClaimed: make(chan struct{}), webhookRelayed: make(chan struct{}),
	}
	s := &server{
		store: store, log: slog.New(slog.DiscardHandler),
		managedPostgres: &managedpostgres.Service{}, mailer: recoveryAlertTestMailer{},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runManagedPostgresRecoveryAlerts(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })

	for _, notification := range []struct {
		name  string
		ready <-chan struct{}
	}{
		{"email", store.mailClaimed},
		{"webhook", store.webhookRelayed},
	} {
		select {
		case <-notification.ready:
		case <-ctx.Done():
			t.Fatalf("first-run %s waited for a stalled environment evaluation", notification.name)
		}
	}
}

func TestFirstRunWebhookProceedsDuringMailDelivery(t *testing.T) {
	mailer := blockingRecoveryAlertMailer{started: make(chan struct{})}
	store := &recoveryAlertIsolationStore{
		environmentStarted: make(chan struct{}), mailClaimed: make(chan struct{}), webhookRelayed: make(chan struct{}),
		firstRunPending: true, waitForMail: mailer.started,
	}
	s := &server{
		store: store, log: slog.New(slog.DiscardHandler),
		managedPostgres: &managedpostgres.Service{}, mailer: mailer,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runManagedPostgresRecoveryAlerts(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-store.webhookRelayed:
	case <-ctx.Done():
		t.Fatal("first-run webhook waited for a stalled mail send")
	}
}
