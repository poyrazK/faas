// adr: 20261226173000
package api

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The server downloads the repository before it answers, which may take longer
// than any other JSON request.
func TestIssueFixRequestsOutlastTheDownload(t *testing.T) {
	c := NewClient("https://api.example.test", "fp_live_x")
	if long, ok := c.http.Transport.(agentReasonTransport).longAnswer.(*http.Transport); !ok || long.ResponseHeaderTimeout <= IssueFixGitHubTimeout {
		t.Fatalf("header wait %+v", long)
	}
	if got := c.operationHTTP(IssueFixClientTimeout).Timeout; got <= IssueFixGitHubTimeout {
		t.Fatalf("timeout %s", got)
	}
	c.http.Transport = agentReasonTransport{
		next: transportFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("sent with the 30 s header wait") }),
		longAnswer: transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"f"}`)), Request: r}, nil
		}),
	}
	if fix, err := c.GetIssueFix(t.Context(), "app", "issue", "f"); err != nil || fix.ID != "f" {
		t.Fatalf("read %+v, %v", fix, err)
	}
	if fix, err := c.OpenIssueFixPullRequest(t.Context(), "app", "issue", "f", OpenIssueFixPullRequestRequest{}); err != nil || fix.ID != "f" {
		t.Fatalf("opened %+v, %v", fix, err)
	}
}
