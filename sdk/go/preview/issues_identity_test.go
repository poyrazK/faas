package preview

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIssueReporterWithoutTokenUsesWorkloadIdentity(t *testing.T) {
	t.Setenv("GREGALE_ISSUE_TOKEN", "")
	var mu sync.Mutex
	minted := 0
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/token" {
			if r.URL.Query().Get("audience") != IssuesAudience {
				t.Errorf("audience = %q", r.URL.Query().Get("audience"))
			}
			minted++
			fmt.Fprintf(w, `{"access_token":"jwt-%d","expires_in":300}`, minted)
			return
		}
		auth = append(auth, r.Header.Get("Authorization"))
		if len(auth) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	identity := server.URL + "/token"
	reporter, err := NewIssueReporter(IssueReporterOptions{BaseURL: server.URL, App: "exports", IdentityEndpoint: identity, RetryDelay: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if reporter.CaptureException(errors.New("boom")) == "" {
		t.Fatal("capture refused")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := reporter.Close(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auth) != 2 || auth[0] != "Bearer jwt-1" || auth[1] != "Bearer jwt-2" {
		t.Fatalf("authorization headers = %v", auth)
	}
}

func TestIssueReporterOutsideGregaleNeedsToken(t *testing.T) {
	t.Setenv("GREGALE_ISSUE_TOKEN", "")
	t.Setenv("FAAS_WORKLOAD_IDENTITY_ENDPOINT", "")
	if _, err := NewIssueReporter(IssueReporterOptions{BaseURL: "https://api.gregale.dev", App: "exports"}); err == nil || !strings.Contains(err.Error(), "issue ingest token") {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("GREGALE_ISSUE_TOKEN", "g_issue_from_env")
	reporter, err := NewIssueReporter(IssueReporterOptions{BaseURL: "https://api.gregale.dev", App: "exports"})
	if err != nil {
		t.Fatal(err)
	}
	_ = reporter.Close(context.Background())
}
