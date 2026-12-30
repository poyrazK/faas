package agents_test

// adr: 20261222121500 — amendment 7

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const liveScoreToken = "gsc_live"

type fakeScores struct {
	account, run string
	put          *agentstore.Score
	scores       []agentstore.Score
	token        agentstore.NewScoreToken
	err          error
}

func (f *fakeScores) PutScore(_ context.Context, account, run string, in agentstore.Score) (agentstore.Score, error) {
	f.account, f.run, f.put = account, run, &in
	return in, f.err
}
func (f *fakeScores) Scores(context.Context, string, string) ([]agentstore.Score, error) {
	return f.scores, f.err
}
func (f *fakeScores) DeleteScore(context.Context, string, string, string, *string) error {
	return f.err
}
func (f *fakeScores) CreateScoreToken(_ context.Context, _, _ string, n agentstore.NewScoreToken) (time.Time, error) {
	f.token = n
	return time.Now().Add(n.TTL), f.err
}
func (f *fakeScores) RevokeScoreTokens(context.Context, string, string) error { return f.err }
func (f *fakeScores) ScoreTokenByHash(_ context.Context, hash []byte) (agentstore.ScoreToken, error) {
	if want := sha256.Sum256([]byte(liveScoreToken)); string(hash) != string(want[:]) {
		return agentstore.ScoreToken{}, agentstore.ErrScoreTokenInvalid
	}
	return agentstore.ScoreToken{AccountID: "a", RunID: runID, Name: "feedback", Rater: "visitor", Origins: []string{"https://app.example.com"},
		ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func scoresHandler(store *fakeScores, on bool) *agents.Handler {
	h := newHandler(&fakeStore{})
	h.Scores = store
	h.ScoresEnabled = func(state.Account) bool { return on }
	h.ScoreAccount = func(_ context.Context, id string) (state.Account, error) {
		return state.Account{ID: id, Plan: api.PlanPro, Status: state.AccountActive}, nil
	}
	return h
}

func TestPutScore(t *testing.T) {
	path := map[string]string{"id": runID, "name": "accuracy"}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"accuracy", `{"value":0.5,"rater":"u_1","comment":"key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ-abcdefghijklmnopqrstuvwxyz-AA"}`, 200},
		{"accuracy", `{"value":0}`, 200},
		{"accuracy", `{}`, 400},
		{"accuracy", `{"value":1.01}`, 400},
		{"accuracy", `{"value":-0.1}`, 400},
		{"accuracy", `{"value":1,"rater":"a b"}`, 400},
		{"accuracy", `{"value":1,"rater":"` + strings.Repeat("a", 129) + `"}`, 400},
		{"accuracy", `{"value":1,"comment":"` + strings.Repeat("a", 2001) + `"}`, 400},
		{"Accuracy", `{"value":1}`, 400},
		{api.AgentRatingScoreName, `{"value":1}`, 400}, // only a customer rates
	} {
		store := &fakeScores{}
		path["name"] = tc.name
		h := scoresHandler(store, true)
		rec := serve(h.PutScore, api.PlanPro, http.MethodPut, "/", tc.body, path)
		if rec.Code != tc.status || (store.put != nil) != (tc.status == 200) {
			t.Errorf("%s %.60s: %d %s", tc.name, tc.body, rec.Code, rec.Body)
		}
		if store.put != nil && (store.put.Source != api.AgentRunScoreSourceAPI || strings.Contains(store.put.Comment, "sk-ant-api03-abc")) {
			t.Errorf("stored %+v", store.put)
		}
	}
	rec := httptest.NewRecorder()
	h := scoresHandler(&fakeScores{}, false)
	h.ScoreRoute((*agents.Handler).ListScores, rec, httptest.NewRequest(http.MethodGet, "/", nil), state.Account{Plan: api.PlanPro})
	if rec.Code != http.StatusNotFound {
		t.Errorf("scores that are off answered %d", rec.Code)
	}
}

func TestCreateScoreToken(t *testing.T) {
	path := map[string]string{"id": runID}
	for body, status := range map[string]int{
		`{"allowed_origins":["https://App.example.com/"]}`:                                                201,
		`{"name":"accuracy","rater":"u_1","ttl_seconds":2592000,"allowed_origins":["https://a.example"]}`: 201,
		`{"allowed_origins":[]}`:                                          400,
		`{"allowed_origins":["*"]}`:                                       400,
		`{"allowed_origins":["http://a.example"]}`:                        400,
		`{"allowed_origins":["https://a.example"],"ttl_seconds":59}`:      400,
		`{"allowed_origins":["https://a.example"],"name":"Bad name"}`:     400,
		`{"allowed_origins":["https://a.example"],"ttl_seconds":2592001}`: 400,
	} {
		store := &fakeScores{}
		rec := serve(scoresHandler(store, true).CreateScoreToken, api.PlanPro, http.MethodPost, "/", body, path)
		if rec.Code != status {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
		if status != 201 {
			continue
		}
		if !strings.Contains(rec.Body.String(), `"gsc_`) || rec.Header().Get("Cache-Control") != "no-store" || store.token.Rater == "" || store.token.Name == "" || len(store.token.Hash) != 32 {
			t.Errorf("%s: %s, stored %+v", body, rec.Body, store.token)
		}
	}
}

func TestVisitorScore(t *testing.T) {
	call := func(h *agents.Handler, method, token, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/agent-score", strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		if method == http.MethodPut {
			h.PutVisitorScore(rec, r)
		} else {
			h.GetVisitorScore(rec, r)
		}
		return rec
	}
	const page = "https://app.example.com"
	for _, tc := range []struct {
		name, token, origin, body string
		on                        bool
		status                    int
	}{
		{"accepted", liveScoreToken, page, `{"value":1,"comment":"good"}`, true, 200},
		{"from a server", liveScoreToken, "", `{"value":1}`, true, 200},
		{"another page", liveScoreToken, "https://evil.example", `{"value":1}`, true, 403},
		{"unknown token", "gsc_other", page, `{"value":1}`, true, 401},
		{"an API key", "fp_live_x", page, `{"value":1}`, true, 401},
		{"no token", "", page, `{"value":1}`, true, 401},
		{"switched off", liveScoreToken, page, `{"value":1}`, false, 401},
		{"names a rater", liveScoreToken, page, `{"value":1,"rater":"someone"}`, true, 400},
		{"out of range", liveScoreToken, page, `{"value":7}`, true, 400},
	} {
		store := &fakeScores{}
		rec := call(scoresHandler(store, tc.on), http.MethodPut, tc.token, tc.origin, tc.body)
		if rec.Code != tc.status || (store.put != nil) != (tc.status == 200) {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
			continue
		}
		if store.put != nil && (store.run != runID || store.put.Source != api.AgentRunScoreSourceUser || store.put.Rater != "visitor" || store.put.Name != "feedback") {
			t.Errorf("%s: stored %+v for %s", tc.name, store.put, store.run)
		}
		if tc.origin == page && rec.Code != 401 && rec.Header().Get("Access-Control-Allow-Origin") != page {
			t.Errorf("%s: the page cannot read the answer", tc.name)
		}
	}

	// A visitor sees their own score and no other.
	store := &fakeScores{scores: []agentstore.Score{{Name: "feedback", Source: "api", Rater: "visitor", Value: 0.1, Comment: "internal"},
		{Name: "feedback", Source: "user", Rater: "someone", Value: 0.2, Comment: "theirs"}}}
	if rec := call(scoresHandler(store, true), http.MethodGet, liveScoreToken, page, ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "value") || strings.Contains(rec.Body.String(), "comment") {
		t.Errorf("a visitor without a score read %d %s", rec.Code, rec.Body)
	}
	// Limits of the owner's account are not named.
	store = &fakeScores{err: &agentstore.LimitError{Limit: "AgentRunScoresMax", Max: 100, Observed: 100}}
	if rec := call(scoresHandler(store, true), http.MethodPut, liveScoreToken, page, `{"value":1}`); rec.Code != http.StatusConflict || strings.Contains(rec.Body.String(), "AgentRunScoresMax") {
		t.Errorf("a full run answered %d %s", rec.Code, rec.Body)
	}
	h, limited := scoresHandler(&fakeScores{}, true), false
	for range api.AgentConversationTokenRequestBurst + 10 {
		limited = limited || call(h, http.MethodGet, liveScoreToken, page, "").Code == http.StatusTooManyRequests
	}
	if !limited {
		t.Error("a token's requests are not paced")
	}
}
