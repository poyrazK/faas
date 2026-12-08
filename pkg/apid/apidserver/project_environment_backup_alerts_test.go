package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/capgate"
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
	target.Subjects = []state.ProjectEnvironmentBackupAlertSubject{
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
