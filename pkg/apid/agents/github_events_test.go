// adr: 20261027090010
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	gitHubEventAccount  = "4f9c0f6e-8a51-4d4b-9a54-5d4b1c2f9e10"
	gitHubEventDelivery = "72d3162e-cc78-11e3-81ab-4c9367dc0958"
)

type fakeGitHubEventStore struct {
	installations map[int64]string
	accounts      map[string]state.Account
	accepted      map[string][]byte
	acceptErr     error
	calls         int
	heard         string // the event type a workflow starts from
}

func (f *fakeGitHubEventStore) ListMatchingEventWorkflows(_ context.Context, accountID, source, eventType, _ string, _ int) ([]state.PublishedEventRecipient, error) {
	if accountID == gitHubEventAccount && source == api.GitHubEventSource && eventType == f.heard {
		return []state.PublishedEventRecipient{{}}, nil
	}
	return nil, nil
}

func (f *fakeGitHubEventStore) AccountIDByGitHubInstallation(_ context.Context, id int64) (string, error) {
	if account, ok := f.installations[id]; ok {
		return account, nil
	}
	return "", state.ErrNotFound
}

func (f *fakeGitHubEventStore) AccountByID(_ context.Context, id string) (state.Account, error) {
	if acct, ok := f.accounts[id]; ok {
		return acct, nil
	}
	return state.Account{}, state.ErrNotFound
}

func (f *fakeGitHubEventStore) AcceptPublishedEvent(_ context.Context, actor, accountID string, payload []byte) (state.PublishedEventAcceptance, error) {
	f.calls++
	if f.acceptErr != nil {
		return state.PublishedEventAcceptance{}, f.acceptErr
	}
	if actor != "githubd" || accountID != gitHubEventAccount {
		return state.PublishedEventAcceptance{}, errors.New("unexpected publisher")
	}
	var envelope eventcontract.Envelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return state.PublishedEventAcceptance{}, err
	}
	if previous, ok := f.accepted[envelope.ID]; ok {
		var prior eventcontract.Envelope
		_ = json.Unmarshal(previous, &prior)
		if string(prior.Data) != string(envelope.Data) {
			return state.PublishedEventAcceptance{}, state.ErrConflict
		}
		return state.PublishedEventAcceptance{Duplicate: true}, nil
	}
	f.accepted[envelope.ID] = payload
	return state.PublishedEventAcceptance{}, nil
}

func newFakeGitHubEventStore(status state.AccountStatus) *fakeGitHubEventStore {
	return &fakeGitHubEventStore{installations: map[int64]string{7: gitHubEventAccount},
		accounts: map[string]state.Account{gitHubEventAccount: {ID: gitHubEventAccount, Status: status, Plan: api.PlanPro}},
		accepted: map[string][]byte{}}
}

func gitHubEventData(t *testing.T, edit func(*api.GitHubPullRequestEvent)) []byte {
	t.Helper()
	event := api.GitHubPullRequestEvent{Action: "opened", InstallationID: 7,
		Repository: api.GitHubEventRepository{FullName: "octo/api"},
		PullRequest: api.GitHubEventPullRequest{Number: 42, Title: "Fix", State: "open",
			Head: api.GitHubEventRef{Ref: "fix", SHA: strings.Repeat("a", 40), Repository: "octo/api"},
			Base: api.GitHubEventRef{Ref: "main", SHA: strings.Repeat("b", 40)}}}
	if edit != nil {
		edit(&event)
	}
	data, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestGitHubEventsPublish(t *testing.T) {
	store := newFakeGitHubEventStore(state.AccountActive)
	notified := 0
	events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return true },
		Notify: func(context.Context) { notified++ }, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	ctx := context.Background()

	result, err := events.Publish(ctx, gitHubEventDelivery, 7, "pull_request.opened", gitHubEventData(t, nil))
	if err != nil || !result.Published || result.Duplicate || result.AccountID != gitHubEventAccount || notified != 1 {
		t.Fatalf("Publish() = %+v, %v; notified %d", result, err, notified)
	}
	var envelope eventcontract.Envelope
	if err := json.Unmarshal(store.accepted[gitHubEventDelivery], &envelope); err != nil {
		t.Fatal(err)
	}
	var data api.GitHubPullRequestEvent
	if envelope.Source != api.GitHubEventSource || envelope.Type != "pull_request.opened" || envelope.AccountID != gitHubEventAccount ||
		json.Unmarshal(envelope.Data, &data) != nil || data.PullRequest.Number != 42 {
		t.Fatalf("envelope = %+v", envelope)
	}

	result, err = events.Publish(ctx, gitHubEventDelivery, 7, "pull_request.opened", gitHubEventData(t, nil))
	if err != nil || !result.Duplicate || notified != 1 {
		t.Fatalf("repeat Publish() = %+v, %v; notified %d", result, err, notified)
	}
	_, err = events.Publish(ctx, gitHubEventDelivery, 7, "pull_request.opened", gitHubEventData(t, func(e *api.GitHubPullRequestEvent) {
		e.PullRequest.Title = "Other"
	}))
	if !errors.Is(err, agents.ErrGitHubEventConflict) {
		t.Fatalf("conflicting Publish() = %v, want ErrGitHubEventConflict", err)
	}
}

// adr: 20261030125501 §4 — a published event also goes to the threads
// subscribed with gregale_github_subscribe, a repeated delivery too, since
// their failure makes githubd retry it.
func TestGitHubEventsPublishReachesSubscriptions(t *testing.T) {
	store := newFakeGitHubEventStore(state.AccountActive)
	var calls []string
	var fail error
	events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return true },
		Subscriptions: func(_ context.Context, accountID, deliveryID string, event api.GitHubPullRequestEvent) error {
			calls = append(calls, accountID+" "+deliveryID+" "+event.Type()+" "+event.Repository.FullName)
			return fail
		}}
	ctx := context.Background()
	for range 2 {
		if _, err := events.Publish(ctx, gitHubEventDelivery, 7, "pull_request.opened", gitHubEventData(t, nil)); err != nil {
			t.Fatal(err)
		}
	}
	want := gitHubEventAccount + " " + gitHubEventDelivery + " pull_request.opened octo/api"
	if len(calls) != 2 || calls[0] != want || calls[1] != want {
		t.Fatalf("subscription calls %v", calls)
	}
	fail = errors.New("connection refused")
	if _, err := events.Publish(ctx, gitHubEventDelivery, 7, "pull_request.opened", gitHubEventData(t, nil)); err == nil {
		t.Fatal("a failed subscription delivery was not reported, so githubd would not retry it")
	}
}

func TestGitHubEventsPublishSkips(t *testing.T) {
	cases := []struct {
		name         string
		installation int64
		status       state.AccountStatus
		allowed      func(state.Account) bool
		want         string
	}{
		{"no account", 8, state.AccountActive, func(state.Account) bool { return true }, agents.GitHubEventSkippedNoAccount},
		{"outside rollout", 7, state.AccountActive, func(state.Account) bool { return false }, agents.GitHubEventSkippedNotEnabled},
		{"no rollout", 7, state.AccountActive, nil, agents.GitHubEventSkippedNotEnabled},
		{"suspended", 7, state.AccountSuspended, func(state.Account) bool { return true }, agents.GitHubEventSkippedNotEnabled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeGitHubEventStore(tc.status)
			events := agents.GitHubEvents{Store: store, Allowed: tc.allowed}
			data := gitHubEventData(t, func(e *api.GitHubPullRequestEvent) { e.InstallationID = tc.installation })
			result, err := events.Publish(context.Background(), gitHubEventDelivery, tc.installation, "pull_request.opened", data)
			if err != nil || result.Published || result.Skipped != tc.want || store.calls != 0 {
				t.Fatalf("Publish() = %+v, %v; %d accepts", result, err, store.calls)
			}
		})
	}
}

func TestGitHubEventsPublishRefusesMalformed(t *testing.T) {
	valid := func(t *testing.T) []byte { return gitHubEventData(t, nil) }
	cases := []struct {
		name         string
		delivery     string
		installation int64
		eventType    string
		data         func(*testing.T) []byte
	}{
		{"upper delivery", strings.ToUpper(gitHubEventDelivery), 7, "pull_request.opened", valid},
		{"delivery not a GUID", "delivery-1", 7, "pull_request.opened", valid},
		{"type mismatch", gitHubEventDelivery, 7, "pull_request.closed", valid},
		{"installation mismatch", gitHubEventDelivery, 9, "pull_request.opened", valid},
		{"unknown field", gitHubEventDelivery, 7, "pull_request.opened", func(*testing.T) []byte {
			return []byte(`{"action":"opened","installation_id":7,"body":"x"}`)
		}},
		{"invalid event", gitHubEventDelivery, 7, "pull_request.opened", func(t *testing.T) []byte {
			return gitHubEventData(t, func(e *api.GitHubPullRequestEvent) { e.PullRequest.Head.SHA = "abc" })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeGitHubEventStore(state.AccountActive)
			events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return true }}
			_, err := events.Publish(context.Background(), tc.delivery, tc.installation, tc.eventType, tc.data(t))
			if !errors.Is(err, api.ErrGitHubEventInvalid) || store.calls != 0 {
				t.Fatalf("Publish() = %v with %d accepts, want ErrGitHubEventInvalid", err, store.calls)
			}
		})
	}
}

func TestGitHubEventsPublishStoreFailure(t *testing.T) {
	store := newFakeGitHubEventStore(state.AccountActive)
	store.acceptErr = errors.New("database down")
	events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return true }}
	_, err := events.Publish(context.Background(), gitHubEventDelivery, 7, "pull_request.opened", gitHubEventData(t, nil))
	if err == nil || errors.Is(err, api.ErrGitHubEventInvalid) || errors.Is(err, agents.ErrGitHubEventConflict) {
		t.Fatalf("Publish() = %v, want a retryable error", err)
	}
}

func TestGitHubEventsRerun(t *testing.T) {
	const data = `{"installation_id":7,"repository":{"id":42,"full_name":"octo/api","private":false},"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	for _, tc := range []struct {
		name         string
		data         string
		installation int64
		status       state.AccountStatus
		allowed      bool
		skipped      string
		reruns       int
		invalid      bool
	}{
		{name: "runs again", data: data, installation: 7, status: state.AccountActive, allowed: true, reruns: 1},
		{name: "other installation", data: data, installation: 8, status: state.AccountActive, allowed: true, invalid: true},
		{name: "short commit", data: strings.Replace(data, "aaaa", "", 1), installation: 7, status: state.AccountActive, allowed: true, invalid: true},
		{name: "run without a Check number", data: strings.Replace(data, `"head_sha"`, `"run_id":"72d3162e-cc78-11e3-81ab-4c9367dc0958","head_sha"`, 1), installation: 7, status: state.AccountActive, allowed: true, invalid: true},
		{name: "unknown installation", data: strings.Replace(data, ":7,", ":8,", 1), installation: 8, status: state.AccountActive, allowed: true, skipped: agents.GitHubEventSkippedNoAccount},
		{name: "outside the rollout", data: data, installation: 7, status: state.AccountActive, skipped: agents.GitHubEventSkippedNotEnabled},
		{name: "suspended", data: data, installation: 7, status: state.AccountSuspended, allowed: true, skipped: agents.GitHubEventSkippedNotEnabled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, reruns := newFakeGitHubEventStore(tc.status), 0
			events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return tc.allowed },
				Reruns: func(_ context.Context, acct state.Account, e api.GitHubCheckRerunEvent) error {
					if acct.ID != gitHubEventAccount || e.Repository.ID != 42 {
						t.Errorf("re-run %+v for %s", e, acct.ID)
					}
					reruns++
					return nil
				}}
			result, err := events.Rerun(t.Context(), gitHubEventDelivery, tc.installation, []byte(tc.data))
			if errors.Is(err, api.ErrGitHubEventInvalid) != tc.invalid || !tc.invalid && err != nil {
				t.Fatalf("Rerun() = %v", err)
			}
			if result.Skipped != tc.skipped || reruns != tc.reruns || len(store.accepted) != 0 {
				t.Fatalf("result %+v, %d re-runs, %d published", result, reruns, len(store.accepted))
			}
		})
	}
}

func TestGitHubEventsPush(t *testing.T) {
	const data = `{"installation_id":7,"repository":{"id":42,"full_name":"octo/api","private":false},"branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	store := newFakeGitHubEventStore(state.AccountActive)
	var got []api.GitHubPushEvent
	events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return true },
		Pushes: func(_ context.Context, _ state.Account, e api.GitHubPushEvent) error {
			got = append(got, e)
			return nil
		}}
	if _, err := events.Push(t.Context(), gitHubEventDelivery, 7, []byte(data)); err != nil || len(got) != 1 || got[0].Branch != "main" || len(store.accepted) != 0 {
		t.Fatalf("pushes %+v, %d published: %v", got, len(store.accepted), err)
	}
	for _, bad := range []string{strings.Replace(data, `"main"`, `""`, 1), strings.Replace(data, `"id":42`, `"id":0`, 1), strings.Replace(data, ":7,", ":8,", 1)} {
		if _, err := events.Push(t.Context(), gitHubEventDelivery, 7, []byte(bad)); !errors.Is(err, api.ErrGitHubEventInvalid) {
			t.Fatalf("Push(%s) = %v", bad, err)
		}
	}
}

// adr: 20261231160000 §5 — an issue or a push is stored only when a workflow
// starts from it.
func TestGitHubEventsAutomation(t *testing.T) {
	const push = `{"installation_id":7,"repository":{"id":42,"full_name":"octo/api","private":false},"branch":"main","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	const issue = `{"action":"opened","installation_id":7,"repository":{"id":42,"full_name":"octo/api","default_branch":"main","private":false},` +
		`"issue":{"number":9,"title":"Broken","body":"","state":"open","author":"ada"},"by_member":true}`
	for eventType, data := range map[string]string{api.GitHubPushAutomationEventType: push, "issues.opened": issue} {
		for _, heard := range []string{"", eventType} {
			store := newFakeGitHubEventStore(state.AccountActive)
			store.heard = heard
			events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return true }}
			result, err := events.Automation(t.Context(), gitHubEventDelivery, 7, eventType, []byte(data))
			if want := heard != ""; err != nil || result.Published != want || (len(store.accepted) == 1) != want {
				t.Errorf("%s heard by %q: %+v %v", eventType, heard, result, err)
			}
		}
	}
	events := agents.GitHubEvents{Store: newFakeGitHubEventStore(state.AccountActive), Allowed: func(state.Account) bool { return true }}
	for eventType, data := range map[string]string{"issues.labeled": issue, api.GitHubPushAutomationEventType: issue} {
		if _, err := events.Automation(t.Context(), gitHubEventDelivery, 7, eventType, []byte(data)); !errors.Is(err, api.ErrGitHubEventInvalid) {
			t.Errorf("%s with other data: %v", eventType, err)
		}
	}
}

// adr: 20261225190000 — a request to an agent is published once, and starts
// neither subscriptions nor what watches pull request activity.
func TestGitHubEventsComment(t *testing.T) {
	const data = `{"installation_id":7,"repository":{"id":42,"full_name":"octo/api","private":false},` +
		`"pull_request":{"number":42,"title":"Fix","state":"open","draft":false,"merged":false,"fork":false,` +
		`"head":{"ref":"fix","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"base":{"ref":"main","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},` +
		`"comment":{"id":9,"author":"ada","agent":"triage","request":"look"}}`
	store, woken, allowed := newFakeGitHubEventStore(state.AccountActive), 0, true
	unexpected := func(context.Context, state.Account, api.GitHubPullRequestEvent) error {
		return errors.New("a comment is no pull request activity")
	}
	events := agents.GitHubEvents{Store: store, Allowed: func(state.Account) bool { return allowed }, Notify: func(context.Context) { woken++ }, Observe: unexpected,
		Subscriptions: func(context.Context, string, string, api.GitHubPullRequestEvent) error {
			return errors.New("a comment reaches no subscription")
		}}
	for _, duplicate := range []bool{false, true} {
		result, err := events.Comment(t.Context(), gitHubEventDelivery, 7, []byte(data))
		if err != nil || !result.Published || result.Duplicate != duplicate || woken != 1 || len(store.accepted) != 1 {
			t.Fatalf("result %+v, woken %d: %v", result, woken, err)
		}
	}
	var envelope eventcontract.Envelope
	if err := json.Unmarshal(store.accepted[gitHubEventDelivery], &envelope); err != nil || envelope.Type != api.GitHubPullRequestCommentEventType || envelope.Source != api.GitHubEventSource {
		t.Fatalf("envelope %+v %v", envelope, err)
	}
	for _, bad := range []string{strings.Replace(data, `"look"`, `""`, 1), strings.Replace(data, `:7,`, `:8,`, 1), strings.Replace(data, `"state":"open"`, `"state":"closed"`, 1)} {
		if _, err := events.Comment(t.Context(), gitHubEventDelivery, 7, []byte(bad)); !errors.Is(err, api.ErrGitHubEventInvalid) {
			t.Fatalf("Comment(%s) = %v", bad, err)
		}
	}
	allowed = false
	if result, err := events.Comment(t.Context(), gitHubEventDelivery, 7, []byte(data)); err != nil || result.Published || result.Skipped != agents.GitHubEventSkippedNotEnabled {
		t.Fatalf("outside the rollout: %+v %v", result, err)
	}
}
