package consumercreds_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/consumercreds"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

type host struct {
	store    *state.MemStore
	released bool
	audits   []string
}

func (h *host) Store() state.Store { return h.store }
func (h *host) AppRoute(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	app, err := h.store.AppBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || app.AccountID != acct.ID {
		w.WriteHeader(http.StatusNotFound)
		return state.App{}, false
	}
	return app, true
}
func (h *host) Released(state.Account) bool         { return h.released }
func (h *host) PublicOrigin() string                 { return "https://api.example" }
func (h *host) ClientIP(*http.Request) string        { return "192.0.2.1" }
func (h *host) Audit(_ context.Context, event, _ string, _ map[string]any) { h.audits = append(h.audits, event) }

type fixture struct {
	svc      *consumercreds.Service
	host     *host
	identity *age.X25519Identity
	acct     state.Account
	app      state.App
	consumer state.APIConsumer
	key      string
	mux      *http.ServeMux
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st := state.NewMemStore()
	acct, err := st.CreateAccount(ctx, "seller@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "gh-mcp", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := st.CreateAPIConsumer(ctx, acct.ID, app.ID, "ref", "Ada")
	if err != nil {
		t.Fatal(err)
	}
	plaintext, prefix, hash, err := api.GenerateConsumerKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateConsumerKeyForConsumer(ctx, acct.ID, consumer.ID, "k", prefix, hash, []string{"mcp:tools"}, nil); err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	h := &host{store: st, released: true}
	key, err := consumercreds.LinkKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := &consumercreds.Service{Host: h, Recipient: id.Recipient, LinkKey: key}
	mux := http.NewServeMux()
	with := func(f func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { f(w, r, acct) }
	}
	mux.HandleFunc("GET /v1/apps/{slug}/consumer-credential-fields", with(svc.ListFields))
	mux.HandleFunc("PUT /v1/apps/{slug}/consumer-credential-fields/{name}", with(svc.PutField))
	mux.HandleFunc("DELETE /v1/apps/{slug}/consumer-credential-fields/{name}", with(svc.DeleteField))
	mux.HandleFunc("GET /v1/consumer-credentials/{slug}", svc.List)
	mux.HandleFunc("PUT /v1/consumer-credentials/{slug}/{name}", svc.Put)
	mux.HandleFunc("DELETE /v1/consumer-credentials/{slug}/{name}", svc.Delete)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/credentials/state", svc.PageState)
	mux.HandleFunc("PUT /v1/consumer-signup/{slug}/credentials/{name}", svc.PagePut)
	return &fixture{svc: svc, host: h, identity: id, acct: acct, app: app, consumer: consumer, key: plaintext, mux: mux}
}

func (f *fixture) do(t *testing.T, method, path, bearer string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, &buf)
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *fixture) declare(t *testing.T) {
	t.Helper()
	w := f.do(t, "PUT", "/v1/apps/gh-mcp/consumer-credential-fields/github_token", "",
		api.PutConsumerCredentialFieldRequest{Label: "GitHub token", Pattern: "^ghp_"})
	if w.Code != http.StatusOK {
		t.Fatalf("declare = %d %s", w.Code, w.Body)
	}
}

// adr: 20261206150000
func TestSellerDeclaresOnlyWhenReleased(t *testing.T) {
	f := newFixture(t)
	f.host.released = false
	w := f.do(t, "PUT", "/v1/apps/gh-mcp/consumer-credential-fields/github_token", "", api.PutConsumerCredentialFieldRequest{Label: "GitHub token"})
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), api.CodeCapabilityNotReleased) {
		t.Fatalf("unreleased declare = %d %s", w.Code, w.Body)
	}
	f.host.released = true
	f.declare(t)
	w = f.do(t, "GET", "/v1/apps/gh-mcp/consumer-credential-fields", "", nil)
	var list api.ConsumerCredentialFieldsResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Fields) != 1 || !list.Fields[0].Required {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
}

// adr: 20261206150000
func TestConsumerSetsSealedBoundValue(t *testing.T) {
	f := newFixture(t)
	f.declare(t)
	const secret = "ghp_secretvalue123"
	if w := f.do(t, "PUT", "/v1/consumer-credentials/gh-mcp/github_token", "ck_bogus", api.PutConsumerCredentialRequest{Value: secret}); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad key = %d", w.Code)
	}
	w := f.do(t, "PUT", "/v1/consumer-credentials/gh-mcp/github_token", f.key, api.PutConsumerCredentialRequest{Value: "sk-wrong"})
	if w.Code != http.StatusUnprocessableEntity || strings.Contains(w.Body.String(), "sk-wrong") {
		t.Fatalf("pattern mismatch = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "PUT", "/v1/consumer-credentials/gh-mcp/github_token", f.key, api.PutConsumerCredentialRequest{Value: secret}); w.Code != http.StatusNoContent {
		t.Fatalf("set = %d %s", w.Code, w.Body)
	}
	// Only the consumer domain identity opens it, under the namespace that
	// names its account, consumer and field.
	creds := f.host.store
	list, err := creds.ListConsumerCredentials(context.Background(), f.acct.ID, f.app.ID, f.consumer.ID)
	if err != nil || len(list) != 1 || list[0].KeyID != f.identity.Recipient().String() {
		t.Fatalf("stored = %+v, %v", list, err)
	}
	sealed := sealedValue(t, f)
	ns, plain, err := secretbox.OpenBytesMulti([]*age.X25519Identity{f.identity}, sealed)
	if err != nil || string(plain) != secret || ns != api.ConsumerCredentialNamespace(f.acct.ID, f.consumer.ID, "github_token") {
		t.Fatalf("open = %q %q %v", ns, plain, err)
	}
	w = f.do(t, "GET", "/v1/consumer-credentials/gh-mcp", f.key, nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), secret) || !strings.Contains(w.Body.String(), `"set":true`) {
		t.Fatalf("status = %d %s", w.Code, w.Body)
	}
	var status api.ConsumerCredentialsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || !strings.HasPrefix(status.SetupURL, "https://api.example/v1/consumer-signup/gh-mcp/credentials?token=") {
		t.Fatalf("setup url = %q %v", status.SetupURL, err)
	}
}

// adr: 20261206150000
func TestNoRecipientRefusesToStore(t *testing.T) {
	f := newFixture(t)
	f.declare(t)
	f.svc.Recipient = func() *age.X25519Recipient { return nil }
	w := f.do(t, "PUT", "/v1/consumer-credentials/gh-mcp/github_token", f.key, api.PutConsumerCredentialRequest{Value: "ghp_x"})
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), api.CodeConsumerCredentialsUnavailable) {
		t.Fatalf("unstaged = %d %s", w.Code, w.Body)
	}
}

// adr: 20261206150000
func TestPageLink(t *testing.T) {
	f := newFixture(t)
	if link, _, err := f.svc.Link(context.Background(), f.acct.ID, f.app.ID, f.consumer.ID); err != nil || link != "" {
		t.Fatalf("link without fields = %q %v", link, err)
	}
	f.declare(t)
	link, expires, err := f.svc.Link(context.Background(), f.acct.ID, f.app.ID, f.consumer.ID)
	if err != nil || link == "" || expires.Sub(time.Now()) > api.ConsumerCredentialLinkTTL+time.Minute {
		t.Fatalf("link = %q %v %v", link, expires, err)
	}
	u, _ := url.Parse(link)
	token := u.Query().Get("token")
	if w := f.do(t, "PUT", "/v1/consumer-signup/gh-mcp/credentials/github_token", "", map[string]string{"token": token, "value": "ghp_page"}); w.Code != http.StatusNoContent {
		t.Fatalf("page put = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "GET", "/v1/consumer-signup/gh-mcp/credentials/state?token="+url.QueryEscape(token), "", nil); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"set":true`) || strings.Contains(w.Body.String(), "ghp_page") {
		t.Fatalf("page state = %d %s", w.Code, w.Body)
	}
	tampered := token[:len(token)-2] + "xx"
	if w := f.do(t, "GET", "/v1/consumer-signup/gh-mcp/credentials/state?token="+url.QueryEscape(tampered), "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("tampered = %d", w.Code)
	}
	f.svc.Now = func() time.Time { return time.Now().Add(2 * api.ConsumerCredentialLinkTTL) }
	if w := f.do(t, "GET", "/v1/consumer-signup/gh-mcp/credentials/state?token="+url.QueryEscape(token), "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("expired = %d", w.Code)
	}
}

// sealedValue reads the stored envelope as secretd would.
func sealedValue(t *testing.T, f *fixture) []byte {
	t.Helper()
	v, err := f.host.store.ConsumerCredentialSealed(context.Background(), f.acct.ID, f.app.ID, f.consumer.ID, "github_token")
	if err != nil {
		t.Fatal(err)
	}
	return v
}
