package githubd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223224611 amendment 12
func TestGetBranchProtection(t *testing.T) {
	code, body, calls := http.StatusOK, "", 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.EscapedPath() != "/repos/octo/api/branches/release%2F1" || r.Header.Get("Authorization") != "Bearer install-token" {
			t.Errorf("request %s", r.URL)
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "install-token", time.Now().Add(time.Hour), nil
	}), time.Minute)
	installs := newMemStoreInstalls()
	if err := installs.Upsert(t.Context(), state.GitHubInstall{AccountID: "owner", InstallationID: 42, AuditGithubLogin: "owner"}); err != nil {
		t.Fatal(err)
	}
	s := NewRecoveryService(&RealService{Installs: installs, BranchHeads: NewHTTPBranchHeads(tokens, &singleHostClient{base: server.Client(), api: server.URL})}, nil, nil)
	for name, tc := range map[string]struct {
		code                   int
		body                   string
		protected, found, fail bool
	}{
		"protected":      {200, `{"name":"release/1","protected":true}`, true, true, false},
		"unprotected":    {200, `{"name":"release/1","protected":false}`, false, true, false},
		"no branch":      {404, `{}`, false, false, false},
		"no answer":      {200, `{"name":"release/1"}`, false, false, true},
		"another branch": {200, `{"name":"main","protected":true}`, false, false, true},
		"GitHub is down": {502, "private", false, false, true},
	} {
		code, body = tc.code, tc.body
		protected, found, err := s.GetBranchProtection(t.Context(), "owner", 42, "octo/api", "release/1")
		if protected != tc.protected || found != tc.found || (err != nil) != tc.fail || err != nil && strings.Contains(err.Error(), "private") {
			t.Errorf("%s: protected %t, found %t, %v", name, protected, found, err)
		}
	}
	calls = 0
	if _, _, err := s.GetBranchProtection(t.Context(), "neighbor", 42, "octo/api", "release/1"); err == nil || calls != 0 {
		t.Errorf("another account: %v after %d calls", err, calls)
	}
	if _, _, err := NewRecoveryService(githubdgrpc.UnimplementedService{}, nil, nil).GetBranchProtection(t.Context(), "owner", 42, "octo/api", "main"); status.Code(err) != codes.Unimplemented {
		t.Errorf("an unconfigured service answered %v", err)
	}
}
