// adr: 20261225190000
package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func gitHubCommentDelivery(t *testing.T, comment string, edit func(map[string]any)) []byte {
	t.Helper()
	body := map[string]any{"action": "created",
		"installation": map[string]any{"id": 7},
		"repository":   map[string]any{"id": 42, "full_name": "octo/api", "default_branch": "main", "private": true},
		"issue":        map[string]any{"number": 42, "state": "open", "pull_request": map[string]any{"url": "https://api.github.com/x"}},
		"comment":      map[string]any{"id": 9, "body": comment, "user": map[string]any{"id": 5, "login": "ada", "type": "User"}},
		"sender":       map[string]any{"id": 5, "login": "ada", "type": "User"}}
	if edit != nil {
		edit(body)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDecodeAgentComment(t *testing.T) {
	set := func(object, key string, value any) func(map[string]any) {
		return func(b map[string]any) { b[object].(map[string]any)[key] = value }
	}
	for name, tc := range map[string]struct {
		comment string
		edit    func(map[string]any)
		ignored bool
		invalid bool
	}{
		"request":            {comment: "@gregale triage look"},
		"managed user":       {comment: "@gregale triage look", edit: func(b map[string]any) { set("sender", "login", "ada_corp")(b) }},
		"other comment":      {comment: "looks good", ignored: true},
		"repair":             {comment: "@gregale repair", ignored: true},
		"edited":             {comment: "@gregale triage look", edit: func(b map[string]any) { b["action"] = "edited" }, ignored: true},
		"an issue":           {comment: "@gregale triage look", edit: func(b map[string]any) { delete(b["issue"].(map[string]any), "pull_request") }, ignored: true},
		"closed":             {comment: "@gregale triage look", edit: set("issue", "state", "closed"), ignored: true},
		"written by an app":  {comment: "@gregale triage look", edit: set("sender", "type", "Bot"), ignored: true},
		"someone else's":     {comment: "@gregale triage look", edit: set("sender", "id", 6), ignored: true},
		"no installation":    {comment: "@gregale triage look", edit: set("installation", "id", 0), invalid: true},
		"login with a slash": {comment: "@gregale triage look", edit: set("sender", "login", "../x"), invalid: true},
	} {
		got, err := decodeAgentComment(gitHubCommentDelivery(t, tc.comment, tc.edit))
		if errors.Is(err, ErrIgnored) != tc.ignored || (err != nil) != (tc.ignored || tc.invalid) {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil && (got.agent != "triage" || got.request != "look") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	long, err := decodeAgentComment(gitHubCommentDelivery(t, "@gregale triage "+strings.Repeat("é", api.GitHubEventRequestMaxBytes), nil))
	if err != nil || len(long.request) > api.GitHubEventRequestMaxBytes || !strings.HasSuffix(long.request, agentCommentCut) {
		t.Fatalf("long request keeps %d bytes: %v", len(long.request), err)
	}
}

type fakeAgentComments struct {
	push    bool
	pr      string
	err     error
	checked int
}

func (f *fakeAgentComments) CanPush(_ context.Context, installation int64, repository, login string, userID int64) (bool, error) {
	f.checked++
	if installation != 7 || repository != "octo/api" || login != "ada" || userID != 5 {
		return false, errors.New("asked about someone else")
	}
	return f.push, f.err
}

func (f *fakeAgentComments) PullRequest(context.Context, int64, string, int) (gitHubPullRequestWire, bool, error) {
	var wire gitHubPullRequestWire
	if f.pr == "" {
		return wire, false, nil
	}
	return wire, true, json.Unmarshal([]byte(f.pr), &wire.PullRequest)
}

func commentedPullRequest(state, headRepo string) string {
	return `{"number":42,"title":"Fix","state":"` + state + `","user":{"login":"mallory"},"head":{"ref":"fix","sha":"` + strings.Repeat("A", 40) +
		`","repo":{"full_name":"` + headRepo + `"}},"base":{"ref":"main","sha":"` + strings.Repeat("b", 40) + `"}}`
}

// Only a person who can push starts an agent, and only on an open pull request.
func TestHandleAgentComment(t *testing.T) {
	const deliveryID = "72D3162E-CC78-11E3-81AB-4C9367DC0958"
	for name, tc := range map[string]struct {
		comment   string
		client    fakeAgentComments
		publisher recordingAutomationEvents
		published int
		fork      bool
		wantErr   bool
	}{
		"published":         {comment: "@gregale triage look", client: fakeAgentComments{push: true, pr: commentedPullRequest("open", "octo/api")}, published: 1},
		"fork":              {comment: "@gregale triage look", client: fakeAgentComments{push: true, pr: commentedPullRequest("open", "mallory/api")}, published: 1, fork: true},
		"cannot push":       {comment: "@gregale triage look", client: fakeAgentComments{pr: commentedPullRequest("open", "octo/api")}},
		"closed since":      {comment: "@gregale triage look", client: fakeAgentComments{push: true, pr: commentedPullRequest("closed", "octo/api")}},
		"gone":              {comment: "@gregale triage look", client: fakeAgentComments{push: true}},
		"GitHub is down":    {comment: "@gregale triage look", client: fakeAgentComments{err: errors.New("503")}, wantErr: true},
		"older apid":        {comment: "@gregale triage look", client: fakeAgentComments{push: true, pr: commentedPullRequest("open", "octo/api")}, publisher: recordingAutomationEvents{err: ErrAutomationEventRejected}, published: 1},
		"apid is down":      {comment: "@gregale triage look", client: fakeAgentComments{push: true, pr: commentedPullRequest("open", "octo/api")}, publisher: recordingAutomationEvents{err: errors.New("down")}, published: 1, wantErr: true},
		"no request at all": {comment: "nice work", client: fakeAgentComments{push: true}},
	} {
		t.Run(name, func(t *testing.T) {
			svc := newUnboundService()
			svc.AutomationEvents, svc.AgentComments = &tc.publisher, &tc.client
			err := svc.HandleWebhookDelivery(t.Context(), WebhookDelivery{DeliveryID: deliveryID, EventType: "issue_comment", Payload: gitHubCommentDelivery(t, tc.comment, nil)})
			if (err != nil) != tc.wantErr || errors.Is(err, errUnprocessableWebhook) {
				t.Fatalf("HandleWebhookDelivery() = %v", err)
			}
			if len(tc.publisher.events) != tc.published {
				t.Fatalf("published %d, want %d", len(tc.publisher.events), tc.published)
			}
			if tc.published == 0 {
				return
			}
			got := tc.publisher.events[0]
			var event api.GitHubPullRequestCommentEvent
			if err := json.Unmarshal(got.Data, &event); err != nil {
				t.Fatal(err)
			}
			if got.Type != api.GitHubPullRequestCommentEventType || got.DeliveryID != strings.ToLower(deliveryID) || got.InstallationID != 7 || event.Validate() != nil ||
				event.Comment != (api.GitHubEventComment{ID: 9, Author: "ada", Agent: "triage", Request: "look"}) ||
				event.PullRequest.Head.SHA != strings.Repeat("a", 40) || event.PullRequest.Fork != tc.fork || event.Repository.FullName != "octo/api" {
				t.Fatalf("%s %+v", got.Type, event)
			}
		})
	}
}

func TestHTTPAgentComments(t *testing.T) {
	status, answer := http.StatusOK, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer installation-token" ||
			r.URL.Path != "/repos/octo/api/collaborators/ada/permission" && r.URL.Path != "/repos/octo/api/pulls/42" {
			t.Errorf("request %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	tokens := NewTokenCache(fakeFetcher(func(context.Context, int64) (string, time.Time, error) {
		return "installation-token", time.Now().Add(time.Hour), nil
	}), time.Minute)
	client := NewHTTPAgentComments(tokens, &singleHostClient{base: srv.Client(), api: srv.URL})
	for name, tc := range map[string]struct {
		status  int
		answer  string
		allowed bool
		wantErr bool
	}{
		"write":           {200, `{"permission":"write","user":{"id":5,"type":"User"}}`, true, false},
		"admin":           {200, `{"permission":"admin","user":{"id":5,"type":"User"}}`, true, false},
		"read":            {200, `{"permission":"read","user":{"id":5,"type":"User"}}`, false, false},
		"renamed account": {200, `{"permission":"admin","user":{"id":6,"type":"User"}}`, false, false},
		"not known":       {404, `{}`, false, false},
		"rate limited":    {403, `{}`, false, true},
		"down":            {503, `{}`, false, true},
		"garbage":         {200, `{`, false, true},
	} {
		status, answer = tc.status, tc.answer
		if got, err := client.CanPush(t.Context(), 7, "octo/api", "ada", 5); got != tc.allowed || (err != nil) != tc.wantErr {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	status, answer = http.StatusOK, commentedPullRequest("open", "octo/api")
	if pr, ok, err := client.PullRequest(t.Context(), 7, "octo/api", 42); err != nil || !ok || pr.PullRequest.Head.Ref != "fix" {
		t.Fatalf("%+v %v %v", pr, ok, err)
	}
	if id, repo, _, _ := webhookDeliveryMetadata("issue_comment", gitHubCommentDelivery(t, "@gregale triage look", nil)); id != 7 || repo != "octo/api" {
		t.Fatalf("delivery of installation %d, repository %q", id, repo)
	}
}
