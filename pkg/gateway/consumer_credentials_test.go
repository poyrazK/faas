package gateway

// adr: 20261206150000 — the gateway names the consumer, references its set
// header fields for vmmd, and refuses a call missing a required field before
// wake: JSON-RPC -32042 with the credentials page for MCP calls, 428 for
// anything else.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type fakeCredentialSource struct {
	fields    []ConsumerCredentialField
	set       map[string]bool
	err       error
	setCalls  int
	fieldCall int
}

func (f *fakeCredentialSource) ConsumerCredentialFields(context.Context, string, string) ([]ConsumerCredentialField, error) {
	f.fieldCall++
	return f.fields, f.err
}

func (f *fakeCredentialSource) ConsumerCredentialsSet(context.Context, string, string, string) (map[string]bool, error) {
	f.setCalls++
	return f.set, f.err
}

type fakeCredentialLinker struct{ url string }

func (f fakeCredentialLinker) CredentialsLink(context.Context, string, string, string) (string, time.Time, error) {
	return f.url, time.Now().Add(time.Hour), nil
}

func credentialRequest(consumerID string, mcp *mcpRequest) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	r.Header.Set("Gregale-Credential-Github-Token", "forged")
	r.Header.Set("gregale-consumer-id", "forged")
	stripReservedConsumerHeaders(r.Header)
	ctx := withAuthenticated(r.Context(), Authenticated{ConsumerID: consumerID})
	if mcp != nil {
		ctx = context.WithValue(ctx, mcpRequestKey{}, *mcp)
		r.Header.Set(api.MCPGatewayAuthorizedHeader, "rule-1")
	}
	return r.WithContext(ctx)
}

func TestApplyConsumerCredentials(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1", Slug: "gh-tools"}
	fields := []ConsumerCredentialField{
		{Name: "github_token", Label: "GitHub token", Required: true, Delivery: api.ConsumerCredentialDeliveryHeader},
		{Name: "org", Label: "Org", Delivery: api.ConsumerCredentialDeliveryHeader},
		{Name: "sdk_key", Label: "SDK key", Delivery: api.ConsumerCredentialDeliveryFetch},
	}
	const page = "https://api.example/v1/consumer-signup/gh-tools/credentials?token=t"
	handler := func(src *fakeCredentialSource) *Handler {
		return (&Handler{}).WithConsumerCredentials(src, fakeCredentialLinker{url: page})
	}

	t.Run("forged reserved headers are stripped", func(t *testing.T) {
		r := credentialRequest("", nil)
		if len(r.Header) != 0 {
			t.Fatalf("headers = %v", r.Header)
		}
	})

	t.Run("no consumer or no fields passes untouched", func(t *testing.T) {
		src := &fakeCredentialSource{}
		h := handler(src)
		for _, consumer := range []string{"", "consumer-1"} {
			r := credentialRequest(consumer, nil)
			if !h.applyConsumerCredentials(httptest.NewRecorder(), r, &statusRecorder{}, app) {
				t.Fatal("refused")
			}
			if r.Header.Get(api.ConsumerIDHeader) != "" || len(edgeSecretHeadersFrom(r.Context())) != 0 {
				t.Fatalf("stamped: %v", r.Header)
			}
		}
	})

	t.Run("set header fields become references and the result is cached", func(t *testing.T) {
		src := &fakeCredentialSource{fields: fields, set: map[string]bool{"github_token": true, "sdk_key": true}}
		h := handler(src)
		for range 2 {
			r := credentialRequest("consumer-1", nil)
			if !h.applyConsumerCredentials(httptest.NewRecorder(), r, &statusRecorder{}, app) {
				t.Fatal("refused")
			}
			if got := r.Header.Get(api.ConsumerIDHeader); got != "consumer-1" {
				t.Fatalf("consumer header = %q", got)
			}
			refs := edgeSecretHeadersFrom(r.Context())
			if len(refs) != 2 || refs[0].GetName() != "Gregale-Credential-github-token" || refs[0].GetAction() != "set" ||
				refs[0].GetConsumerId() != "consumer-1" || refs[0].GetCredentialName() != "github_token" ||
				refs[0].GetSecretId() != "" || refs[0].GetSecretAppId() != app.ID {
				t.Fatalf("header ref = %v", refs)
			}
			if refs[1].GetName() != api.CredentialTicketHeader || refs[1].GetAction() != "fetch" || refs[1].GetCredentialName() != "sdk_key" {
				t.Fatalf("fetch ref = %v", refs[1])
			}
		}
		if src.setCalls != 1 || src.fieldCall != 1 {
			t.Fatalf("lookups: fields %d set %d", src.fieldCall, src.setCalls)
		}
	})

	t.Run("missing required field refuses MCP calls with URL elicitation", func(t *testing.T) {
		src := &fakeCredentialSource{fields: fields, set: map[string]bool{}}
		h := handler(src)
		for range 2 {
			w := httptest.NewRecorder()
			r := credentialRequest("consumer-1", &mcpRequest{id: json.RawMessage(`7`), method: "tools/call"})
			if h.applyConsumerCredentials(w, r, &statusRecorder{}, app) {
				t.Fatal("admitted")
			}
			var answer struct {
				ID    int `json:"id"`
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
					Data    struct {
						Code         string              `json:"code"`
						Elicitations []map[string]string `json:"elicitations"`
					} `json:"data"`
				} `json:"error"`
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &answer) != nil {
				t.Fatalf("answer %d %s", w.Code, w.Body)
			}
			e := answer.Error
			if answer.ID != 7 || e.Code != mcpURLElicitationRequired || !strings.Contains(e.Message, "gh-tools needs your GitHub token") ||
				e.Data.Code != api.CodeConsumerCredentialRequired || len(e.Data.Elicitations) != 1 ||
				e.Data.Elicitations[0]["url"] != page || e.Data.Elicitations[0]["mode"] != "url" {
				t.Fatalf("answer = %s", w.Body)
			}
			if observedStatus(r, http.StatusOK) != http.StatusPreconditionRequired {
				t.Fatal("telemetry status is not 428")
			}
		}
		// A refusal is not cached: the value entered on the page counts at once.
		if src.setCalls != 2 {
			t.Fatalf("set lookups = %d", src.setCalls)
		}
		src.set = map[string]bool{"github_token": true}
		r := credentialRequest("consumer-1", &mcpRequest{id: json.RawMessage(`8`), method: "tools/call"})
		if !h.applyConsumerCredentials(httptest.NewRecorder(), r, &statusRecorder{}, app) {
			t.Fatal("refused after the value was set")
		}
	})

	t.Run("listing MCP methods pass without the field", func(t *testing.T) {
		h := handler(&fakeCredentialSource{fields: fields, set: map[string]bool{}})
		for _, method := range []string{"initialize", "tools/list"} {
			r := credentialRequest("consumer-1", &mcpRequest{id: json.RawMessage(`1`), method: method})
			if !h.applyConsumerCredentials(httptest.NewRecorder(), r, &statusRecorder{}, app) {
				t.Fatalf("%s refused", method)
			}
		}
		r := credentialRequest("consumer-1", nil)
		r.Header.Set(api.MCPGatewayAuthorizedHeader, "rule-1") // a notification: no id
		if !h.applyConsumerCredentials(httptest.NewRecorder(), r, &statusRecorder{}, app) {
			t.Fatal("notification refused")
		}
	})

	t.Run("non-MCP request gets a 428 problem with setup_url", func(t *testing.T) {
		h := handler(&fakeCredentialSource{fields: fields, set: map[string]bool{}})
		w := httptest.NewRecorder()
		if h.applyConsumerCredentials(w, credentialRequest("consumer-1", nil), &statusRecorder{}, app) {
			t.Fatal("admitted")
		}
		var p api.Problem
		if w.Code != http.StatusPreconditionRequired || json.Unmarshal(w.Body.Bytes(), &p) != nil ||
			p.Code != api.CodeConsumerCredentialRequired || p.SetupURL != page || p.Credential != "github_token" {
			t.Fatalf("problem %d %s", w.Code, w.Body)
		}
	})

	t.Run("store failure fails closed", func(t *testing.T) {
		h := handler(&fakeCredentialSource{err: errors.New("db down")})
		w := httptest.NewRecorder()
		if h.applyConsumerCredentials(w, credentialRequest("consumer-1", nil), &statusRecorder{}, app) || w.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d", w.Code)
		}
	})
}

func TestInvalidateConsumerCredentials(t *testing.T) {
	app := App{ID: "app-1", AccountID: "acct-1"}
	other := App{ID: "app-2", AccountID: "acct-1"}
	src := &fakeCredentialSource{
		fields: []ConsumerCredentialField{{Name: "github_token", Required: true, Delivery: api.ConsumerCredentialDeliveryHeader}},
		set:    map[string]bool{"github_token": true},
	}
	h := (&Handler{}).WithConsumerCredentials(src, nil)
	backend := &PGBackend{}
	backend.InvalidateConsumerCredentials("app-1") // unarmed: a no-op
	backend.SetConsumerCredentialInvalidator(h.InvalidateConsumerCredentials)
	call := func(a App) bool {
		return h.applyConsumerCredentials(httptest.NewRecorder(), credentialRequest("consumer-1", nil), &statusRecorder{}, a)
	}
	for _, a := range []App{app, other} {
		if !call(a) {
			t.Fatalf("%s refused", a.ID)
		}
	}
	// The consumer removes the value; apid's notify names app-1.
	src.set = map[string]bool{}
	backend.InvalidateConsumerCredentials("app-1")
	if call(app) {
		t.Fatal("app-1 still served after its credential cache was dropped")
	}
	if !call(other) {
		t.Fatal("app-2's cache was dropped by app-1's notify")
	}
	backend.InvalidateConsumerCredentials("")
	if call(other) {
		t.Fatal("a full flush kept app-2's cache")
	}
}
