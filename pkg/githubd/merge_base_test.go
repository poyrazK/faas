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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261218233807 amendment 10 — a comparison too large for
// GetCIChangedFiles still has a merge base.
func TestGetMergeBase(t *testing.T) {
	base, head, merge := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	code, body := http.StatusOK, `{"status":"diverged","total_commits":4000,"merge_base_commit":{"sha":"`+merge+`"},"commits":[{"sha":"x"}]}`
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/repos/octo/api/compare/"+base+"..."+head || r.URL.Query().Get("page") != "2" || r.Header.Get("Authorization") != "Bearer install-token" {
			t.Errorf("request %s", r.URL)
		}
		w.Header().Set("Link", `<https://api.github.com/next>; rel="next"`)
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
	s := NewRecoveryService(&RealService{Installs: installs, CIChanges: NewHTTPCIChangedFiles(tokens, &singleHostClient{base: server.Client(), api: server.URL})}, nil, nil)
	if got, err := s.GetMergeBase(t.Context(), "owner", 42, "octo/api", base, head); err != nil || got != merge {
		t.Fatalf("merge base %q, %v", got, err)
	}
	calls = 0
	for _, bad := range []struct{ account, repository, base string }{{"neighbor", "octo/api", base}, {"owner", "../api", base}, {"owner", "octo/api", "main"}} {
		if _, err := s.GetMergeBase(t.Context(), bad.account, 42, bad.repository, bad.base, head); err == nil || calls != 0 {
			t.Errorf("%+v: %v after %d calls", bad, err, calls)
		}
	}
	for _, tc := range []struct {
		code, want int
		body       string
	}{{http.StatusNotFound, http.StatusBadRequest, ""}, {http.StatusBadGateway, http.StatusServiceUnavailable, "private"}, {http.StatusOK, http.StatusServiceUnavailable, `{}`}} {
		code, body = tc.code, tc.body
		_, err := s.GetMergeBase(t.Context(), "owner", 42, "octo/api", base, head)
		if p := api.AsProblem(err); p == nil || p.Status != tc.want || strings.Contains(p.Detail, "private") {
			t.Errorf("answer %d %q: %v", tc.code, tc.body, err)
		}
	}
	if _, err := NewRecoveryService(githubdgrpc.UnimplementedService{}, nil, nil).GetMergeBase(t.Context(), "owner", 42, "octo/api", base, head); status.Code(err) != codes.Unimplemented {
		t.Errorf("an unconfigured service answered %v", err)
	}
}
