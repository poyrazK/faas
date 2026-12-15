package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeployEventFixturesCompareRouting(t *testing.T) {
	for _, tc := range []struct {
		name       string
		flags      []string
		expect     string
		wantExit   int
		removeAll  bool
		readDenied bool
	}{
		{name: "mismatch blocks dry run", flags: []string{"--dry-run", "--json"}, expect: `["would_deliver"]`, wantExit: 1},
		{name: "server diff renders intentional change", flags: []string{"--server-diff"}, expect: `["content_filter_mismatch"]`},
		{name: "empty manifest removes active subscriptions", flags: []string{"--diff", "--json"}, expect: `[]`, removeAll: true},
		{name: "lenient allows fixture mismatch", flags: []string{"--dry-run", "--lenient", "--json"}, expect: `["would_deliver"]`},
		{name: "unreadable active set fails closed", flags: []string{"--dry-run", "--lenient"}, expect: `["content_filter_mismatch"]`, wantExit: 3, readDenied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := eventTestDirectory(t)
			const manifest = `event_triggers:
  - source: billing.*
    type: invoice.paid
    schema_versions: [v1]
    filter: '{"data":{"amount":{"$gt":200}}}'
`
			proposed := manifest
			if tc.removeAll {
				proposed = "event_triggers: []\n"
			}
			writeEventTestFile(t, filepath.Join(dir, "gregale.yaml"), proposed)
			writeEventTestFile(t, filepath.Join(dir, "package.json"), `{"scripts":{"start":"node server.js"}}`)
			writeEventTestFile(t, filepath.Join(dir, "server.js"), "require('http').createServer((req, res) => res.end('ok')).listen(process.env.PORT || 8080)\n")
			writeEventTestFile(t, filepath.Join(dir, "events.json"), `[{"name":"large invoice","event":{"id":"invoice-private-fixture","source":"billing.stripe","type":"invoice.paid","schemaversion":"v1","data":{"amount":150}},"expect":`+tc.expect+`}]`)
			server := eventFixturePreviewAPI(t, tc.readDenied)
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_events_test")

			args := append([]string{"deploy", "--name", "invoice-worker", "--worktree", "--event-fixtures", "events.json"}, tc.flags...)
			stdout, stderr, restore := main.SwapIO(t)
			defer restore()
			if code := main.Run(args); code != tc.wantExit {
				t.Fatalf("exit=%d want=%d stdout=%q stderr=%q", code, tc.wantExit, stdout.String(), stderr())
			}
			if tc.readDenied {
				if !strings.Contains(stderr(), "subscription snapshot unavailable") || strings.Contains(stdout.String(), "Event routing fixtures") {
					t.Fatalf("unavailable snapshot stdout=%q stderr=%q", stdout.String(), stderr())
				}
				return
			}
			if tc.flags[0] == "--server-diff" {
				for _, want := range []string{`"large invoice"`, "billing.* / invoice.paid (1 → 0 matches)", "Active active-match would_deliver", "Proposed #1 content_filter_mismatch"} {
					if !strings.Contains(stdout.String(), want) {
						t.Errorf("missing %q in %s", want, stdout.String())
					}
				}
				return
			}
			assertEventRoutingFixtureReport(t, stdout.Bytes(), tc.removeAll)
		})
	}
}

func TestDeployEventFixturesRequireRemotePreview(t *testing.T) {
	eventTestDirectory(t)
	t.Setenv("FAAS_API", "https://offline.invalid")
	code, stderr := main.RunWithStderr(t, func() int {
		return main.Run([]string{"deploy", "--name", "invoice-worker", "--event-fixtures", "events.json"})
	})
	if code != 1 || !strings.Contains(stderr, "--event-fixtures requires --dry-run") {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
}

func eventFixturePreviewAPI(t *testing.T, readDenied bool) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(eventFixturePreviewHandler(t, readDenied))
	t.Cleanup(server.Close)
	return server
}

func eventFixturePreviewHandler(t *testing.T, readDenied bool) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/apps/invoice-worker/diff" {
			body, err := io.ReadAll(r.Body)
			if err != nil || strings.Contains(string(body), "invoice-private-fixture") || !strings.Contains(string(body), `"event_subscriptions"`) {
				t.Errorf("server diff should receive the manifest subscription spec: body=%q err=%v", body, err)
			}
			_, _ = io.WriteString(w, `{"slug":"invoice-worker","plan":"hobby","diff":{"slug":"invoice-worker","changes":[],"breaks":[]},"blocking":false}`)
			return
		}
		if r.Method != http.MethodGet {
			t.Errorf("deploy preview made unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected write", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/apps/invoice-worker":
			_, _ = io.WriteString(w, `{"id":"app-1","slug":"invoice-worker","type":"app"}`)
		case "/v1/apps/invoice-worker/deployments":
			_, _ = io.WriteString(w, `{"items":[]}`)
		case "/v1/apps/invoice-worker/env":
			_, _ = io.WriteString(w, `{"env":[]}`)
		case "/v1/account":
			_, _ = io.WriteString(w, `{"plan":"hobby"}`)
		case "/v1/apps", "/v1/crons", "/v1/apps/invoice-worker/edge-rules":
			_, _ = io.WriteString(w, `[]`)
		case "/v1/apps/invoice-worker/event-subscriptions":
			if readDenied {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "subscriptions_unavailable", "Unavailable", "subscription snapshot unavailable"))
				return
			}
			_, _ = io.WriteString(w, `{"app_slug":"invoice-worker","subscriptions":[
  {"id":"active-version","source":"billing.*","type":"invoice.paid","schema_versions":["v2"],"filter":{},"enabled":true},
  {"id":"active-match","source":"billing.*","type":"invoice.paid","schema_versions":["v1"],"filter":{"data":{"amount":{"$gt":100}}},"enabled":true},
  {"id":"disabled-match","source":"billing.*","type":"invoice.paid","filter":{},"enabled":false}
]}`)
		default:
			http.NotFound(w, r)
		}
	}
}

func assertEventRoutingFixtureReport(t *testing.T, body []byte, removeAll bool) {
	t.Helper()
	var report struct {
		api.DiffResponse
		Preview struct {
			EventRouting struct {
				Passed   bool `json:"passed"`
				Fixtures []struct {
					Name   string `json:"name"`
					Groups []struct {
						ActiveMatches   int `json:"active_matches"`
						ProposedMatches int `json:"proposed_matches"`
						Active          []struct {
							ID     string `json:"subscription_id"`
							Actual string `json:"actual"`
						} `json:"active"`
						Proposed []struct {
							Subscription int    `json:"subscription"`
							Actual       string `json:"actual"`
							Expected     string `json:"expected"`
						} `json:"proposed"`
					} `json:"groups"`
				} `json:"fixtures"`
			} `json:"event_routing"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("invalid preview JSON: %v\n%s", err, body)
	}
	routing := report.Preview.EventRouting
	if len(routing.Fixtures) != 1 || routing.Fixtures[0].Name != "large invoice" || len(routing.Fixtures[0].Groups) != 1 {
		t.Fatalf("missing routing comparison: %s", body)
	}
	group := routing.Fixtures[0].Groups[0]
	if group.ActiveMatches != 1 || group.ProposedMatches != 0 || len(group.Active) != 2 ||
		group.Active[0].ID != "active-version" || group.Active[0].Actual != "schema_version_mismatch" ||
		group.Active[1].ID != "active-match" || group.Active[1].Actual != "would_deliver" {
		t.Fatalf("incorrect active comparison: %s", body)
	}
	if removeAll {
		if len(group.Proposed) != 0 || !routing.Passed || report.Blocking {
			t.Fatalf("intentional removal should pass: %s", body)
		}
		return
	}
	if len(group.Proposed) != 1 || group.Proposed[0].Subscription != 1 || group.Proposed[0].Actual != "content_filter_mismatch" ||
		group.Proposed[0].Expected != "would_deliver" || routing.Passed || !report.Blocking || !strings.Contains(string(body), `"event_fixture_mismatch"`) {
		t.Fatalf("missing blocking expectation mismatch: %s", body)
	}
}
