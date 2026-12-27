// adr: 20261226173000
package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const draftedFix = "38ad5060-28e6-4ba5-ac6a-9990691c11c3"

// runIssueFix runs an issues fix command against an API that answers the
// explanations and one finished fix, and returns the POST requests it got.
func runIssueFix(t *testing.T, action string, args ...string) (code int, output string, posts map[string]string) {
	t.Helper()
	posts = map[string]string{}
	fix := `{"id":"` + draftedFix + `","state":"succeeded","source_commit":"abc","summary":"Adds a check","changes_sha256":"d1",` +
		`"files":[{"path":"a.js","change":"modified","mode":"100644","patch":"-old\n+new\u001b[31m\n"},{"path":"logo.png","change":"added","size_bytes":3,"patch_omitted":"binary"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost:
			var body json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			posts[r.URL.Path[strings.Index(r.URL.Path, "/fixes"):]] = string(body)
			if strings.HasSuffix(r.URL.Path, "/pull-request") {
				_, _ = w.Write([]byte(fix + `,"pull_request":{"number":12,"url":"https://github.com/acme/shop/pull/12"}}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"` + draftedFix + `","state":"queued"}`))
		case strings.HasSuffix(r.URL.Path, "/explanations"):
			_, _ = w.Write([]byte(`{"items":[{"id":"e3","state":"running","source_commit":"abc"},{"id":"e2","state":"succeeded"},{"id":"e1","state":"succeeded","source_commit":"abc"}]}`))
		default:
			_, _ = w.Write([]byte(fix + `}`))
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	previousOut, previousErr := osStdout, osStderr
	osStdout, osStderr = &out, &out
	defer func() { osStdout, osStderr = previousOut, previousErr }()
	code = cmdIssueFix(action, append(args, "--app", "my-api"))
	return code, out.String(), posts
}

func TestIssueFixStartsFromTheNewestExplanationWithSource(t *testing.T) {
	code, out, posts := runIssueFix(t, "fix", explainedIssue)
	if code != 0 || !strings.Contains(posts["/fixes"], `"explanation_id":"e1"`) || !strings.Contains(out, "debug issue fix get "+explainedIssue+" "+draftedFix) {
		t.Fatalf("exit %d, posted %v\n%s", code, posts, out)
	}
}

func TestIssueFixShowsItsDiff(t *testing.T) {
	code, out, _ := runIssueFix(t, "fix-show", explainedIssue, draftedFix)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for _, want := range []string{"-old\n+new\\x1b[31m\n", "no diff: binary, 3 bytes", "no tests were run", "Changes SHA-256: d1", "fix open-pr " + explainedIssue} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestIssueFixOpenPRNeedsAReviewedDiff(t *testing.T) {
	route := "/fixes/" + draftedFix + "/pull-request"
	// Nobody can answer the prompt here, so nothing is opened.
	if code, out, posts := runIssueFix(t, "fix-open-pr", explainedIssue, draftedFix); code == 0 || len(posts) != 0 {
		t.Fatalf("without an answer: exit %d, posted %v\n%s", code, posts, out)
	}
	if code, _, posts := runIssueFix(t, "fix-open-pr", explainedIssue, draftedFix, "--yes"); code == 0 || len(posts) != 0 {
		t.Fatalf("--yes alone: exit %d, posted %v", code, posts)
	}
	code, out, posts := runIssueFix(t, "fix-open-pr", explainedIssue, draftedFix, "--yes", "--changes-sha256", "d1")
	if code != 0 || !strings.Contains(posts[route], `"changes_sha256":"d1"`) || !strings.Contains(out, "Draft pull request #12: https://github.com/acme/shop/pull/12") {
		t.Fatalf("with the digest: exit %d, posted %v\n%s", code, posts, out)
	}
}

func TestIssueFixWithoutChanges(t *testing.T) {
	var out bytes.Buffer
	renderIssueFix(&out, api.IssueFix{ID: "run", State: api.IssueFixNoChanges, Summary: "The cause is outside the repository."})
	if !strings.Contains(out.String(), "(no_changes,") || strings.Contains(out.String(), "no tests were run") {
		t.Fatal(out.String())
	}
}
