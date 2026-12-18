package consumerteam_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/consumerteam"
	"github.com/onebox-faas/faas/pkg/state"
)

type host struct {
	store    *state.MemStore
	released bool
	audits   []string
	emailOn  bool
	sendErr  error
	sent     []sentEmail
	relayed  []string
}

type sentEmail struct{ to, subject, text, messageID string }

func (h *host) ConsumerEmailOn(context.Context, state.App) bool { return h.emailOn }
func (h *host) SendEmail(_ context.Context, to, subject, text, messageID string) error {
	if h.sendErr != nil {
		return h.sendErr
	}
	h.sent = append(h.sent, sentEmail{to, subject, text, messageID})
	return nil
}
func (h *host) RelayWebhook(_ context.Context, event state.AppWebhookEvent, sourceID string) {
	h.relayed = append(h.relayed, string(event)+":"+sourceID)
}

func (h *host) Store() state.Store                    { return h.store }
func (h *host) Released(context.Context, string) bool { return h.released }
func (h *host) PublicOrigin() string                  { return "https://api.example" }
func (h *host) ClientIP(*http.Request) string         { return "192.0.2.1" }
func (h *host) Audit(_ context.Context, e, _ string, _ map[string]any) {
	h.audits = append(h.audits, e)
}
func (h *host) IssueConsumerKey(ctx context.Context, c state.APIConsumer, name string, scopes []string) (state.ConsumerKey, string, *api.Problem) {
	plaintext, prefix, hash, err := api.GenerateConsumerKey()
	if err != nil {
		return state.ConsumerKey{}, "", api.ErrInternal("key")
	}
	k, err := h.store.CreateConsumerKeyForConsumer(ctx, c.AccountID, c.ID, name, prefix, hash, scopes, nil)
	if err != nil {
		return state.ConsumerKey{}, "", api.ErrInternal("key")
	}
	return k, plaintext, nil
}

type fixture struct {
	host     *host
	acct     state.Account
	app      state.App
	consumer state.APIConsumer
	owner    string // the owner's key: issued before teams, so it has no member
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
	app, err := st.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "team-mcp", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := st.CreateAPIConsumer(ctx, acct.ID, app.ID, "ref", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	h := &host{store: st, released: true}
	_, plaintext, problem := h.IssueConsumerKey(ctx, consumer, "owner", []string{"write", "billing"})
	if problem != nil {
		t.Fatal(problem)
	}
	key, err := consumerteam.LinkKey(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := &consumerteam.Service{Host: h, LinkKey: key}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/consumer-team/{slug}/members", svc.Members)
	mux.HandleFunc("POST /v1/consumer-team/{slug}/members", svc.Invite)
	mux.HandleFunc("PATCH /v1/consumer-team/{slug}/members/{member_id}", svc.Update)
	mux.HandleFunc("DELETE /v1/consumer-team/{slug}/members/{member_id}", svc.Remove)
	mux.HandleFunc("POST /v1/consumer-team/{slug}/transfer", svc.Transfer)
	mux.HandleFunc("GET /v1/consumer-team/{slug}/usage", svc.Usage)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/join", svc.Join)
	mux.HandleFunc("GET /v1/consumer-signup/{slug}/team/state", svc.PageState)
	mux.HandleFunc("POST /v1/consumer-signup/{slug}/team/members", svc.PageInvite)
	return &fixture{host: h, acct: acct, app: app, consumer: consumer, owner: plaintext, mux: mux}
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

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %T: %v: %s", out, err, w.Body.String())
	}
	return out
}

func code(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	return decode[api.Problem](t, w).Code
}

// seats gives the consumer a plan with n seats.
func (f *fixture) seats(t *testing.T, n int) string {
	t.Helper()
	ctx := context.Background()
	plan, err := f.host.store.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: f.acct.ID, AppID: f.app.ID, Name: "team"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.host.store.SetAPIConsumerPlanMaxMembers(ctx, f.acct.ID, plan.ID, n); err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.store.AssignAPIConsumerPlan(ctx, state.APIConsumerPlanAssignment{AccountID: f.acct.ID, AppID: f.app.ID,
		ConsumerID: f.consumer.ID, PlanID: plan.ID, EffectiveFrom: time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	return plan.ID
}

func (f *fixture) invite(t *testing.T, bearer, email, role string) api.InviteConsumerTeamMemberResponse {
	t.Helper()
	w := f.do(t, "POST", "/v1/consumer-team/team-mcp/members", bearer, api.InviteConsumerTeamMemberRequest{Email: email, Role: role})
	if w.Code != http.StatusCreated {
		t.Fatalf("invite %s = %d %s", email, w.Code, w.Body.String())
	}
	return decode[api.InviteConsumerTeamMemberResponse](t, w)
}

func joinToken(t *testing.T, joinURL string) string {
	t.Helper()
	u, err := url.Parse(joinURL)
	if err != nil || u.Path != "/v1/consumer-signup/team-mcp/join" {
		t.Fatalf("join url %q", joinURL)
	}
	return u.Query().Get("token")
}

func (f *fixture) join(t *testing.T, joinURL string) api.JoinConsumerTeamResponse {
	t.Helper()
	w := f.do(t, "POST", "/v1/consumer-signup/team-mcp/join", "", api.JoinConsumerTeamRequest{Token: joinToken(t, joinURL)})
	if w.Code != http.StatusOK {
		t.Fatalf("join = %d %s", w.Code, w.Body.String())
	}
	return decode[api.JoinConsumerTeamResponse](t, w)
}

func (f *fixture) team(t *testing.T, bearer string) api.ConsumerTeamResponse {
	t.Helper()
	w := f.do(t, "GET", "/v1/consumer-team/team-mcp/members", bearer, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("team = %d %s", w.Code, w.Body.String())
	}
	return decode[api.ConsumerTeamResponse](t, w)
}

// adr: 20261209184216
func TestConsumerTeamLifecycle(t *testing.T) {
	f := newFixture(t)
	if w := f.do(t, "GET", "/v1/consumer-team/team-mcp/members", "ck_bogus_key", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad key = %d", w.Code)
	}
	solo := f.team(t, f.owner)
	if solo.YourRole != api.ConsumerTeamRoleOwner || solo.Seats != 1 || solo.SeatsUsed != 1 || len(solo.Members) != 1 || solo.PageURL == "" {
		t.Fatalf("solo team = %+v", solo)
	}
	w := f.do(t, "POST", "/v1/consumer-team/team-mcp/members", f.owner, api.InviteConsumerTeamMemberRequest{Email: "ada@example.com"})
	if w.Code != http.StatusConflict || code(t, w) != api.CodeConsumerTeamMemberCap {
		t.Fatalf("invite on one seat = %d %s", w.Code, w.Body.String())
	}

	f.seats(t, 3)
	f.host.released = false
	w = f.do(t, "POST", "/v1/consumer-team/team-mcp/members", f.owner, api.InviteConsumerTeamMemberRequest{Email: "ada@example.com"})
	if w.Code != http.StatusForbidden || code(t, w) != api.CodeConsumerTeamsNotReleased {
		t.Fatalf("invite unreleased = %d %s", w.Code, w.Body.String())
	}
	f.host.released = true
	// With consumer email on, the invite is mailed with its join link.
	f.host.emailOn = true
	ada := f.invite(t, f.owner, "ada@example.com", "")
	if ada.Member.Role != api.ConsumerTeamRoleMember || ada.Member.Status != "invited" || !ada.Emailed {
		t.Fatalf("ada invite = %+v", ada)
	}
	if len(f.host.sent) != 1 || f.host.sent[0].to != "ada@example.com" || !strings.Contains(f.host.sent[0].text, ada.JoinURL) ||
		f.host.sent[0].messageID != "consumer-team-invite-"+ada.Member.ID {
		t.Fatalf("invite email = %+v", f.host.sent)
	}
	f.host.emailOn = false
	joined := f.join(t, ada.JoinURL)
	if joined.Key == "" || joined.Member.ID != ada.Member.ID || joined.Member.Status != "active" || joined.OAuth {
		t.Fatalf("join = %+v", joined)
	}
	if !slices.Contains(f.host.relayed, string(state.AppWebhookEventConsumerMemberJoined)+":"+ada.Member.ID) {
		t.Fatalf("relayed = %v; want ada's member_joined", f.host.relayed)
	}
	if w := f.do(t, "POST", "/v1/consumer-signup/team-mcp/join", "", api.JoinConsumerTeamRequest{Token: joinToken(t, ada.JoinURL)}); w.Code != http.StatusNotFound ||
		code(t, w) != api.CodeConsumerTeamInviteInvalid {
		t.Fatalf("join twice = %d %s", w.Code, w.Body.String())
	}

	// Ada's key is hers: a member, who cannot invite and sees no page link.
	adaTeam := f.team(t, joined.Key)
	if adaTeam.You != ada.Member.ID || adaTeam.YourRole != api.ConsumerTeamRoleMember || adaTeam.PageURL != "" || adaTeam.SeatsUsed != 2 {
		t.Fatalf("ada's view = %+v", adaTeam)
	}
	if w := f.do(t, "POST", "/v1/consumer-team/team-mcp/members", joined.Key, api.InviteConsumerTeamMemberRequest{Email: "bob@example.com"}); w.Code != http.StatusForbidden {
		t.Fatalf("member invites = %d", w.Code)
	}
	if w := f.do(t, "GET", "/v1/consumer-team/team-mcp/usage?months=2", joined.Key, nil); w.Code != http.StatusOK ||
		len(decode[api.ConsumerTeamUsageResponse](t, w).Members) != 1 {
		t.Fatalf("member usage = %d %s", w.Code, w.Body.String())
	}
	if w := f.do(t, "GET", "/v1/consumer-team/team-mcp/usage?months=13", f.owner, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("usage months=13 = %d", w.Code)
	}

	admin := "admin"
	w = f.do(t, "PATCH", "/v1/consumer-team/team-mcp/members/"+ada.Member.ID, f.owner, api.UpdateConsumerTeamMemberRequest{Role: &admin})
	if w.Code != http.StatusOK || decode[api.ConsumerTeamMember](t, w).Role != admin {
		t.Fatalf("promote = %d %s", w.Code, w.Body.String())
	}
	if w := f.do(t, "PATCH", "/v1/consumer-team/team-mcp/members/"+solo.You, joined.Key, api.UpdateConsumerTeamMemberRequest{Role: &admin}); w.Code != http.StatusForbidden {
		t.Fatalf("admin changes the owner = %d", w.Code)
	}
	bob := f.invite(t, joined.Key, "bob@example.com", "member")
	bobJoined := f.join(t, bob.JoinURL)

	// Removing bob revokes his key; his next call is a 401.
	w = f.do(t, "DELETE", "/v1/consumer-team/team-mcp/members/"+bob.Member.ID, joined.Key, nil)
	if w.Code != http.StatusOK || decode[api.RemoveConsumerTeamMemberResponse](t, w).KeysRevoked != 1 {
		t.Fatalf("remove bob = %d %s", w.Code, w.Body.String())
	}
	if w := f.do(t, "GET", "/v1/consumer-team/team-mcp/members", bobJoined.Key, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("removed member's key = %d", w.Code)
	}

	if w := f.do(t, "POST", "/v1/consumer-team/team-mcp/transfer", joined.Key, api.TransferConsumerTeamRequest{MemberID: ada.Member.ID}); w.Code != http.StatusForbidden {
		t.Fatalf("admin transfers = %d", w.Code)
	}
	if w := f.do(t, "POST", "/v1/consumer-team/team-mcp/transfer", f.owner, api.TransferConsumerTeamRequest{MemberID: ada.Member.ID}); w.Code != http.StatusNoContent {
		t.Fatalf("transfer = %d %s", w.Code, w.Body.String())
	}
	if got := f.team(t, f.owner); got.YourRole != api.ConsumerTeamRoleAdmin {
		t.Fatalf("old owner's role = %s", got.YourRole)
	}
	if got := f.team(t, joined.Key); got.YourRole != api.ConsumerTeamRoleOwner {
		t.Fatalf("new owner's role = %s", got.YourRole)
	}
}

// adr: 20261209184216
func TestConsumerTeamPage(t *testing.T) {
	f := newFixture(t)
	f.seats(t, 2)
	link := f.team(t, f.owner).PageURL
	u, err := url.Parse(link)
	if err != nil || u.Path != "/v1/consumer-signup/team-mcp/team" {
		t.Fatalf("page url %q", link)
	}
	token := u.Query().Get("token")
	if w := f.do(t, "GET", "/v1/consumer-signup/team-mcp/team/state?token="+url.QueryEscape(token), "", nil); w.Code != http.StatusOK ||
		decode[api.ConsumerTeamResponse](t, w).PageURL != "" {
		t.Fatalf("page state = %d %s", w.Code, w.Body.String())
	}
	tampered := token[:len(token)-2] + "AA"
	if w := f.do(t, "GET", "/v1/consumer-signup/team-mcp/team/state?token="+url.QueryEscape(tampered), "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("tampered page token = %d", w.Code)
	}
	w := f.do(t, "POST", "/v1/consumer-signup/team-mcp/team/members", "", map[string]any{"token": token, "email": "cy@example.com"})
	if w.Code != http.StatusCreated || !strings.Contains(decode[api.InviteConsumerTeamMemberResponse](t, w).JoinURL, "/join?token=cti1_") {
		t.Fatalf("page invite = %d %s", w.Code, w.Body.String())
	}
}

// adr: 20261209184216
func TestConsumerTeamOAuthJoinDefersToSignIn(t *testing.T) {
	f := newFixture(t)
	f.seats(t, 2)
	ctx := context.Background()
	plan, err := f.host.store.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: f.acct.ID, AppID: f.app.ID, Name: "free"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.host.store.PutAPIConsumerSignupSettings(ctx, state.APIConsumerSignupSettings{AppID: f.app.ID, AccountID: f.acct.ID,
		Enabled: true, Provider: state.APIConsumerSignupProviderStripe, PlanIDs: []string{plan.ID}, KeyScopes: []string{"write"},
		DisplayName: "Tools", DailyLimit: 10, FreePlanID: plan.ID, OAuthConsumers: true}); err != nil {
		t.Fatal(err)
	}
	inv := f.invite(t, f.owner, "ada@example.com", "")
	out := f.join(t, inv.JoinURL)
	if !out.OAuth || out.Key != "" || out.Member.Status != "invited" {
		t.Fatalf("oauth join = %+v", out)
	}
}

// adr: 20261209184216
func TestSeatsProblem(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if p := consumerteam.SeatsProblem(ctx, f.host.store, f.acct.ID, f.consumer.ID, "", now); p != nil {
		t.Fatalf("solo consumer to the default plan: %+v", p)
	}
	big := f.seats(t, 3)
	f.invite(t, f.owner, "ada@example.com", "")
	p := consumerteam.SeatsProblem(ctx, f.host.store, f.acct.ID, f.consumer.ID, "", now)
	if p == nil || p.Code != api.CodeConsumerTeamOverMemberCap || p.Status != http.StatusConflict || *p.Limit != 1 || *p.Observed != 2 {
		t.Fatalf("team of two to the default plan: %+v", p)
	}
	if p := consumerteam.SeatsProblem(ctx, f.host.store, f.acct.ID, f.consumer.ID, big, now); p != nil {
		t.Fatalf("team of two to three seats: %+v", p)
	}
}
