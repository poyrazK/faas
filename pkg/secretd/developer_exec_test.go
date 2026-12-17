package secretd_test

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"strings"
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

// devExecStore adds env exec's store surface to the shared fake.
type devExecStore struct {
	*fakeStore
	protected map[string]bool
	audit     []string
}

func (s *devExecStore) DeveloperExecScopeProtected(_ context.Context, appID, scope string) (bool, error) {
	return s.protected[appID+"/"+scope], nil
}

func (s *devExecStore) AppSecretKeysInScope(_ context.Context, appID, scope string) ([]string, error) {
	var keys []string
	for k := range s.rows {
		if k.app == appID && k.scope == scope {
			keys = append(keys, k.key)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func (s *devExecStore) DeveloperOpensSince(_ context.Context, userID string, _ time.Time) (int, error) {
	n := 0
	for _, row := range s.audit {
		if strings.HasSuffix(row, "/"+userID) {
			n++
		}
	}
	return n, nil
}

func (s *devExecStore) RecordDeveloperOpen(ctx context.Context, accountID, appID, scope, userID string, _ int, since time.Time, limit int) (bool, error) {
	if n, _ := s.DeveloperOpensSince(ctx, userID, since); n >= limit {
		return false, nil
	}
	s.audit = append(s.audit, accountID+"/"+appID+"/"+scope+"/"+userID)
	return true, nil
}

// ADR-20261128195037 §3: only apid's developer-exec leaf opens a scope's
// values, never production or a protected environment, and every open is
// recorded with the person.
func TestOpenAppSecretsForDeveloper(t *testing.T) {
	f := newFixture(t, 0)
	f.store.rows = map[rowKey][]byte{
		{"app-a", "staging", "API_TOKEN"}:    f.seal(t, "acct-a", secretbox.Envelope{"API_TOKEN": "tok-staging"}),
		{"app-a", "staging", "DB_URL"}:       f.seal(t, "acct-a", secretbox.Envelope{"DB_URL": "postgres://staging"}),
		{"app-a", "production", "API_TOKEN"}: f.seal(t, "acct-a", secretbox.Envelope{"API_TOKEN": "tok-prod"}),
		{"app-a", "release", "API_TOKEN"}:    f.seal(t, "acct-a", secretbox.Envelope{"API_TOKEN": "tok-release"}),
	}
	store := &devExecStore{fakeStore: f.store, protected: map[string]bool{"app-a/release": true}}
	server := secretd.NewServer(store, []*agekey.Identity{f.id}, 0, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithPeerNode(func(context.Context) (string, error) { return f.caller, nil }).
		WithClock(func() time.Time { return f.now })
	open := func(scope string) (map[string]string, codes.Code) {
		resp, err := server.OpenAppSecretsForDeveloper(f.ctx, &secretdpb.OpenAppSecretsForDeveloperRequest{AppId: "app-a", Scope: scope, UserId: "user-1"})
		return resp.GetValues(), status.Code(err)
	}

	f.caller = pki.ApidDeveloperExecClient
	values, code := open("staging")
	if code != codes.OK || values["API_TOKEN"] != "tok-staging" || values["DB_URL"] != "postgres://staging" || len(values) != 2 {
		t.Fatalf("staging = %v, %v", values, code)
	}
	if len(store.audit) != 1 || store.audit[0] != "acct-a/app-a/staging/user-1" {
		t.Fatalf("audit = %v", store.audit)
	}
	for _, scope := range []string{"production", "default", "", "release"} {
		if values, code := open(scope); code != codes.PermissionDenied || len(values) != 0 {
			t.Fatalf("scope %q = %v, %v; want PermissionDenied", scope, values, code)
		}
	}

	// A compute node, or apid's verifier leaf, may not call it.
	for _, caller := range []string{"owner-node", pki.ApidPostgresVerifierClient} {
		f.caller = caller
		if _, code := open("staging"); code != codes.PermissionDenied {
			t.Fatalf("caller %s = %v, want PermissionDenied", caller, code)
		}
	}
	if len(store.audit) != 1 {
		t.Fatalf("refused calls were audited as opens: %v", store.audit)
	}

	// 30 opens per person per hour.
	f.caller = pki.ApidDeveloperExecClient
	for len(store.audit) < 30 {
		if _, code := open("staging"); code != codes.OK {
			t.Fatalf("open %d = %v", len(store.audit), code)
		}
	}
	if _, code := open("staging"); code != codes.ResourceExhausted {
		t.Fatalf("31st open = %v, want ResourceExhausted", code)
	}

	// The developer-exec leaf may not call the node RPCs.
	f.caller = pki.ApidDeveloperExecClient
	if _, err := server.OpenAppSecrets(f.ctx, &secretdpb.OpenAppSecretsRequest{AppId: "app-a"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("OpenAppSecrets from the developer-exec leaf = %v, want PermissionDenied", err)
	}
}
