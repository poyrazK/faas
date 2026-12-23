package secretd_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretd"
)

// taskLoginStore adds database task logins to the shared fake.
type taskLoginStore struct {
	*fakeStore
	tasks   map[string]secretd.PostgresDatabaseTaskLogin
	opened  []string
	failRec bool
}

func (s *taskLoginStore) PostgresDatabaseTaskLogin(_ context.Context, taskID string) (secretd.PostgresDatabaseTaskLogin, error) {
	login, ok := s.tasks[taskID]
	if !ok {
		return secretd.PostgresDatabaseTaskLogin{}, secretd.ErrUnknownPostgresDatabaseTask
	}
	return login, nil
}

func (s *taskLoginStore) RecordPostgresDatabaseTaskLoginOpen(_ context.Context, nodeID, taskID string) error {
	if s.failRec {
		return errors.New("audit down")
	}
	s.opened = append(s.opened, nodeID+"/"+taskID)
	return nil
}

// adr: 20261204214006 — amendment 2: secretd opens a database task's login
// only for the node that owns the task's unexpired start lease, with its
// token, while the task is starting; it records the open first, and the
// envelope must be the task account's DATABASE_URL alone.
func TestOpenPostgresDatabaseTaskLogin(t *testing.T) {
	f := newFixture(t, 0)
	login := func(mut func(*secretd.PostgresDatabaseTaskLogin)) secretd.PostgresDatabaseTaskLogin {
		l := secretd.PostgresDatabaseTaskLogin{
			AccountID: "acct-a", Status: "starting", LeaseToken: "lease-1", LeaseOwner: "n-other",
			LeaseExpiresAt: f.now.Add(time.Minute),
			Ciphertext:     f.seal(t, "acct-a", secretbox.Envelope{"DATABASE_URL": "postgres://task"}),
		}
		if mut != nil {
			mut(&l)
		}
		return l
	}
	store := &taskLoginStore{fakeStore: f.store, tasks: map[string]secretd.PostgresDatabaseTaskLogin{
		"task":          login(nil),
		"expired":       login(func(l *secretd.PostgresDatabaseTaskLogin) { l.LeaseExpiresAt = f.now }),
		"running":       login(func(l *secretd.PostgresDatabaseTaskLogin) { l.Status = "running" }),
		"cancelled":     login(func(l *secretd.PostgresDatabaseTaskLogin) { l.CancelRequested = true }),
		"disabled":      login(func(l *secretd.PostgresDatabaseTaskLogin) { l.LoginDisabled = true }),
		"no-login":      login(func(l *secretd.PostgresDatabaseTaskLogin) { l.Ciphertext = nil }),
		"no-lease":      login(func(l *secretd.PostgresDatabaseTaskLogin) { l.LeaseToken, l.LeaseOwner = "", "" }),
		"other-account": login(func(l *secretd.PostgresDatabaseTaskLogin) { l.AccountID = "acct-b" }),
		"extra-key": login(func(l *secretd.PostgresDatabaseTaskLogin) {
			l.Ciphertext = f.seal(t, "acct-a", secretbox.Envelope{"DATABASE_URL": "postgres://task", "OTHER": "x"})
		}),
		"wrong-key": login(func(l *secretd.PostgresDatabaseTaskLogin) {
			l.Ciphertext = f.seal(t, "acct-a", secretbox.Envelope{"PGURL": "postgres://task"})
		}),
		"not-an-envelope": login(func(l *secretd.PostgresDatabaseTaskLogin) { l.Ciphertext = []byte("garbage") }),
	}}
	server := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil }).
		WithClock(func() time.Time { return f.now })
	open := func(srv *secretd.Server, task, token string) (string, codes.Code) {
		resp, err := srv.OpenPostgresDatabaseTaskLogin(f.ctx, &secretdpb.OpenPostgresDatabaseTaskLoginRequest{TaskId: task, LeaseToken: token})
		return resp.GetValue(), status.Code(err)
	}

	f.caller = "other-node"
	if value, code := open(server, "task", "lease-1"); code != codes.OK || value != "postgres://task" {
		t.Fatalf("lease owner = %q, %v", value, code)
	}
	if len(store.opened) != 1 || store.opened[0] != "n-other/task" {
		t.Fatalf("audit = %v", store.opened)
	}

	for _, tc := range []struct {
		name, caller, task, token string
		want                      codes.Code
	}{
		{"no task id", "other-node", "", "lease-1", codes.InvalidArgument},
		{"no token", "other-node", "task", "", codes.InvalidArgument},
		{"unknown task", "other-node", "missing", "lease-1", codes.PermissionDenied},
		{"another node", "owner-node", "task", "lease-1", codes.PermissionDenied},
		{"not a node", "stranger", "task", "lease-1", codes.PermissionDenied},
		{"purpose-bound identity", pki.ApidPostgresVerifierClient, "task", "lease-1", codes.PermissionDenied},
		{"wrong token", "other-node", "task", "lease-2", codes.PermissionDenied},
		{"expired lease", "other-node", "expired", "lease-1", codes.PermissionDenied},
		{"running", "other-node", "running", "lease-1", codes.PermissionDenied},
		{"cancel requested", "other-node", "cancelled", "lease-1", codes.PermissionDenied},
		{"login turned off", "other-node", "disabled", "lease-1", codes.PermissionDenied},
		{"no login", "other-node", "no-login", "lease-1", codes.PermissionDenied},
		{"no lease", "other-node", "no-lease", "", codes.InvalidArgument},
		{"bound to another account", "other-node", "other-account", "lease-1", codes.FailedPrecondition},
		{"a second key", "other-node", "extra-key", "lease-1", codes.FailedPrecondition},
		{"another key", "other-node", "wrong-key", "lease-1", codes.FailedPrecondition},
		{"not an envelope", "other-node", "not-an-envelope", "lease-1", codes.FailedPrecondition},
	} {
		f.caller = tc.caller
		if value, code := open(server, tc.task, tc.token); code != tc.want || value != "" {
			t.Errorf("%s = %q, %v; want %v and no value", tc.name, value, code, tc.want)
		}
	}
	if len(store.opened) != 1 {
		t.Fatalf("refused opens were recorded: %v", store.opened)
	}

	// An open that cannot be recorded does not happen.
	f.caller = "other-node"
	store.failRec = true
	if value, code := open(server, "task", "lease-1"); code != codes.Unavailable || value != "" {
		t.Fatalf("unrecorded open = %q, %v", value, code)
	}

	// A store without the extension refuses rather than guessing.
	if value, code := open(f.server, "task", "lease-1"); code != codes.Unimplemented || value != "" {
		t.Fatalf("store without task logins = %q, %v", value, code)
	}
}
