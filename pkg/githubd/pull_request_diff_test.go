// adr: 20261027090010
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
)

func TestHTTPPullRequestDiffs(t *testing.T) {
	base, head, own, main := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40)
	pull := `{"title":"Fix it","body":null,"base":{"ref":"main","sha":"` + base + `"},"head":{"ref":"fix","sha":"` + head + `"}}`
	gone := strings.Repeat("e", 40) // a force push took it off the pull request
	const diff = "+one\n+two\n"
	for name, tc := range map[string]struct {
		commit                 string
		exact                  bool
		max                    int64
		pull                   string
		pullStatus, diffStatus int
		want                   githubdgrpc.PullRequestDiff
		code                   codes.Code
	}{
		"current head":      {max: 100, want: githubdgrpc.PullRequestDiff{HeadSHA: head, Diff: []byte(diff)}},
		"the run's commit":  {commit: own, max: 100, want: githubdgrpc.PullRequestDiff{HeadSHA: own, Diff: []byte(diff)}},
		"its head":          {commit: head, max: 100, want: githubdgrpc.PullRequestDiff{HeadSHA: head, Diff: []byte(diff)}},
		"another commit":    {commit: main, max: 100, want: githubdgrpc.PullRequestDiff{HeadSHA: head, Diff: []byte(diff)}},
		"a replaced commit": {commit: gone, exact: true, max: 100, want: githubdgrpc.PullRequestDiff{HeadSHA: gone, Diff: []byte(diff)}},
		"whole lines":       {max: 7, want: githubdgrpc.PullRequestDiff{HeadSHA: head, Diff: []byte("+one\n"), Truncated: true}},
		"exact fit":         {max: int64(len(diff)), want: githubdgrpc.PullRequestDiff{HeadSHA: head, Diff: []byte(diff)}},
		"too large":         {max: 100, diffStatus: http.StatusNotAcceptable, want: githubdgrpc.PullRequestDiff{HeadSHA: head, TooLarge: true}},
		"an issue":          {max: 100, pullStatus: http.StatusNotFound, code: codes.NotFound},
		"GitHub fails":      {max: 100, diffStatus: http.StatusBadGateway, code: codes.Unknown},
		"unreadable":        {max: 100, pull: `{}`, code: codes.Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			commit := head
			if tc.commit == own {
				commit = own
			}
			if tc.exact {
				commit = tc.commit
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer installation-token" {
					t.Error("request without the installation's token")
				}
				code, body := tc.pullStatus, pull
				if tc.pull != "" {
					body = tc.pull
				}
				switch r.URL.Path {
				case "/repos/octo/api/pulls/7":
				case "/repos/octo/api/pulls/7/commits":
					// The run's commit is on the second page.
					code, body = 0, "["+strings.Repeat(`{"sha":"x"},`, 99)+`{"sha":"x"}]`
					if r.URL.Query().Get("page") == "2" {
						body = `[{"sha":"` + own + `"},{"sha":"` + head + `"}]`
					}
				case "/repos/octo/api/compare/" + base + "..." + commit:
					if r.Header.Get("Accept") != "application/vnd.github.diff" {
						t.Errorf("Accept %q", r.Header.Values("Accept"))
					}
					code, body = tc.diffStatus, diff
				default:
					t.Errorf("path %s", r.URL.Path)
				}
				if code != 0 {
					w.WriteHeader(code)
				}
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()
			tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
				return "installation-token", time.Now().Add(time.Hour), nil
			}), time.Minute)
			got, err := NewHTTPPullRequestDiffs(tokens, &singleHostClient{base: srv.Client(), api: srv.URL}).PullRequestDiff(t.Context(),
				githubdgrpc.PullRequestDiffQuery{AccountID: "acct", InstallationID: 42, Repository: "octo/api", Number: 7, HeadSHA: tc.commit, ExactHead: tc.exact, MaxDiffBytes: tc.max})
			if tc.code != codes.OK {
				if err == nil || status.Code(err) != tc.code || strings.Contains(err.Error(), "installation-token") {
					t.Fatalf("%+v %v", got, err)
				}
				return
			}
			if err != nil || got.Title != "Fix it" || got.BaseRef != "main" || got.BaseSHA != base || got.HeadSHA != tc.want.HeadSHA ||
				string(got.Diff) != string(tc.want.Diff) || got.Truncated != tc.want.Truncated || got.TooLarge != tc.want.TooLarge {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}
