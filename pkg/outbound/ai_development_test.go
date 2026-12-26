package outbound

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aidev"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

type testDevelopmentLedger struct {
	token                        aidev.Token
	lookups, reserved, completed int
	denied, exhausted, cached    bool
	call                         string
	cost                         int64
	status                       int
}

func (l *testDevelopmentLedger) Lookup(context.Context, [32]byte) (aidev.Token, error) {
	l.lookups++
	if l.denied {
		return aidev.Token{}, aidev.ErrDenied
	}
	return l.token, nil
}
func (l *testDevelopmentLedger) Reserve(_ context.Context, t aidev.Token, id, model string, cost int64) error {
	if l.exhausted {
		return aidev.ErrBudget
	}
	if model != aidev.PilotModel || cost < 1 || t.ID != l.token.ID {
		return aidev.ErrDenied
	}
	l.reserved++
	l.call = id
	return nil
}
func (l *testDevelopmentLedger) Complete(_ context.Context, id string, status int, cost int64, cached bool) error {
	if id != l.call {
		return aidev.ErrDenied
	}
	l.completed++
	l.cost, l.status, l.cached = cost, status, cached
	return nil
}

func TestDevelopmentPublicAccess(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get(developmentEnvironment) != "" || r.Header.Get("Authorization") != "Bearer provider-secret" {
			t.Error("unexpected credential or development header")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	}))
	defer upstream.Close()
	account, app := uuid.NewString(), uuid.NewString()
	i := phase9Integration(t, "openai", upstream.URL, api.OutboundAIProviderOpenAI, account, app)
	i.ResponseCacheTTLSeconds = 60
	i.AccountPlan = api.PlanFree
	h, _ := phase9Handler(t, upstream.Client(), i)
	ledger := &testDevelopmentLedger{token: aidev.Token{ID: uuid.NewString(), AccountID: account, AppID: app, IntegrationID: i.ID, Models: []string{aidev.PilotModel}, Expires: time.Now().Add(time.Hour), Environment: "preview", Pilot: true, Plan: string(api.PlanFree)}}
	h.Development = ledger
	on := platformflags.Definition{Enabled: true, Default: true}
	h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayDevCredentialsAndCI: {}})
	p := &PublicHandler{Handler: h, Tokens: StaticAccessTokens{}}
	const body = `{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}],"max_tokens":32}`
	key := "a"
	send := func(env, raw string, status int) {
		t.Helper()
		r := httptest.NewRequest("POST", "/i/openai/v1/chat/completions", strings.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+api.OutboundAIAccessTokenPrefix+strings.Repeat(key, 43))
		r.Header.Set(developmentEnvironment, env)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("got %d, want %d: %s", w.Code, status, w.Body.String())
		}
		if status == 200 && w.Header().Get(api.OutboundAICallHeader) != ledger.call {
			t.Fatal("missing usage attribution")
		}
	}
	send("preview", body, 401)
	if ledger.lookups != 0 {
		t.Fatal("dark rollout hit ledger")
	}
	key = "b"
	h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayDevCredentialsAndCI: on})
	send("production", body, 403)
	send("preview", strings.Replace(body, "gpt-4o-mini", "gpt-4o", 1), 403)
	send("preview", strings.Replace(body, `,"max_tokens":32`, "", 1), 403)
	send("preview", strings.Replace(body, "32", "300", 1), 403)
	send("preview", strings.Replace(body, "32", `32,"tools":[]`, 1), 403)
	ledger.exhausted = true
	send("preview", body, 429)
	if hits.Load() != 0 || ledger.reserved != 0 {
		t.Fatal("rejected call contacted provider")
	}
	ledger.exhausted = false
	send("preview", body, 200)
	if ledger.completed != 1 || ledger.status != 200 || ledger.cost != 5 || ledger.cached {
		t.Fatalf("unexpected settlement %+v", ledger)
	}
	send("preview", body, 200)
	if hits.Load() != 1 || !ledger.cached || ledger.cost != 0 {
		t.Fatalf("cache settlement %+v, hits %d", ledger, hits.Load())
	}
	ledger.token.ID = uuid.NewString()
	key = "c"
	send("preview", body, 200)
	if hits.Load() != 2 || ledger.cached {
		t.Fatal("another token read a private cache entry")
	}
	ledger.denied = true
	send("preview", body, 401)
	ledger.denied = false
	h.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on})
	key = "b"
	send("preview", body, 401)
	if hits.Load() != 2 || ledger.completed != 3 {
		t.Fatal("disabled or revoked token reused")
	}
}
