package outboundai

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/aidev"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type developmentHost struct {
	testHost
	app state.App
}

func (h developmentHost) LoadApp(http.ResponseWriter, *http.Request, state.Account, string) (state.App, bool) {
	return h.app, true
}
func (h developmentHost) SealCredential(_ http.ResponseWriter, auth string) ([]byte, bool) {
	return []byte("sealed"), auth == "Bearer private-test-key"
}

type developmentTestStore struct {
	DevelopmentStore
	hash     [32]byte
	token    aidev.Token
	approved bool
}

func (s *developmentTestStore) Issue(_ context.Context, acct, app string, r aidev.Issue, hash [32]byte) (aidev.Token, error) {
	s.hash = hash
	s.token = aidev.Token{ID: uuid.NewString(), AccountID: acct, AppID: app, IntegrationID: r.IntegrationID, Environment: r.Environment, Models: r.Models}
	return s.token, nil
}
func (s *developmentTestStore) Review(_ context.Context, _, _ string, _ aidev.Suite, approve bool) error {
	if approve {
		s.approved = true
	}
	if !s.approved {
		return aidev.ErrDenied
	}
	return nil
}

func TestDevelopmentGateAndPilot(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "pilot@example.invalid", api.PlanFree)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	ledger := &developmentTestStore{}
	svc := Service{Host: developmentHost{testHost{store}, app}, Development: ledger}
	const body = `{"name":"demo","models":["gpt-4o-mini"],"environment":"development","expires_in_hours":1,"budget_millicents":10000,"authorization":"Bearer private-test-key"}`
	issue := func(body string, status int) string {
		t.Helper()
		w := serve(svc.IssueDevelopmentToken, acct, "POST", "/", "", body)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "private-test-key") {
			t.Fatalf("issue status %d, want %d", w.Code, status)
		}
		return w.Body.String()
	}
	issue(body, 404)
	svc.DevelopmentEnabled = func(a state.Account) bool { return a.ID == acct.ID }
	issue(strings.Replace(body, "10000", "10001", 1), 400)
	issue(strings.Replace(body, "development", "production", 1), 400)
	issue(strings.Replace(body, "development", "preview", 1), 400)
	var res struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(issue(body, 201)), &res); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Token, api.OutboundAIAccessTokenPrefix) || sha256.Sum256([]byte(res.Token)) != ledger.hash ||
		ledger.token.AppID != app.ID || ledger.token.AccountID != acct.ID || ledger.token.IntegrationID == "" {
		t.Fatal("incorrect credential binding")
	}
	manifest := `{"name":"suite","version":1,"digest":"` + strings.Repeat("a", 64) + `"}`
	for _, tc := range []struct {
		method string
		want   int
	}{{"POST", 403}, {"PUT", 200}, {"POST", 200}} {
		w := serve(svc.DevelopmentSuite, acct, tc.method, "/", "", manifest)
		if w.Code != tc.want {
			t.Fatalf("review %s: %d %s", tc.method, w.Code, w.Body)
		}
	}
}
