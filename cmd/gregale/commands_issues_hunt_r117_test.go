package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Issues prod hunt r117–r145 CLI fixes: list --all/--limit follow pages,
// assign --assignee me resolves the caller, delete needs --yes, ignore takes
// a duration, and get points at --since when the 24h window is empty.
func TestIssueCLIHuntFixes(t *testing.T) {
	var actions []api.IssueActionRequest
	deleted := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/account":
			_ = json.NewEncoder(w).Encode(api.AccountResponse{ID: "acct-me"})
		case r.URL.Path == "/v1/apps/payments/issues":
			if r.URL.Query().Get("cursor") == "" {
				_ = json.NewEncoder(w).Encode(api.ListIssuesResponse{Items: []api.Issue{{ID: "i1"}, {ID: "i2"}}, NextCursor: "c2"})
				return
			}
			_ = json.NewEncoder(w).Encode(api.ListIssuesResponse{Items: []api.Issue{{ID: "i3"}}})
		case strings.HasSuffix(r.URL.Path, "/actions"):
			var in api.IssueActionRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			actions = append(actions, in)
			_ = json.NewEncoder(w).Encode(api.Issue{ID: "i1", State: "open"})
		case r.Method == http.MethodDelete:
			deleted++
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/apps/payments/issues/i1":
			_ = json.NewEncoder(w).Encode(api.IssueDetail{Issue: api.Issue{ID: "i1", Title: "boom", EventCount: 629}})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	previousOut, previousJSON := (*main.OsStdout), (*main.JsonOutput)
	var out bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &out, true
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = previousOut, previousJSON })

	list := func(args ...string) []api.Issue {
		t.Helper()
		out.Reset()
		if code := main.CmdIssues(append([]string{"list", "--app", "payments"}, args...)); code != 0 {
			t.Fatalf("list %v = %d", args, code)
		}
		var got api.ListIssuesResponse
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Items
	}
	if got := list(); len(got) != 2 {
		t.Fatalf("one page = %d items", len(got))
	}
	if got := list("--all"); len(got) != 3 {
		t.Fatalf("--all = %d items", len(got))
	}
	if got := list("--limit", "3"); len(got) != 3 {
		t.Fatalf("--limit 3 = %d items", len(got))
	}

	if code := main.CmdIssues([]string{"assign", "i1", "--app", "payments", "--assignee", "me"}); code != 0 || len(actions) != 1 || actions[0].AssigneeAccountID != "acct-me" {
		t.Fatalf("assign me = %d %+v", code, actions)
	}
	if code := main.CmdIssues([]string{"ignore", "i1", "--app", "payments", "--until", "7d"}); code != 0 || len(actions) != 2 || actions[1].IgnoredUntil == nil ||
		actions[1].IgnoredUntil.Before(time.Now().Add(6*24*time.Hour)) {
		t.Fatalf("ignore 7d = %d %+v", code, actions)
	}
	if code := main.CmdIssues([]string{"delete", "i1", "--app", "payments"}); code == 0 || deleted != 0 {
		t.Fatal("delete without --yes deleted the issue")
	}
	if code := main.CmdIssues([]string{"delete", "i1", "--app", "payments", "--yes"}); code != 0 || deleted != 1 {
		t.Fatalf("delete --yes = %d, deleted %d", code, deleted)
	}

	(*main.JsonOutput) = false
	out.Reset()
	if code := main.CmdIssues([]string{"get", "i1", "--app", "payments"}); code != 0 || !strings.Contains(out.String(), "--since 7d") {
		t.Fatalf("get without recent events = %d %q", code, out.String())
	}
}
