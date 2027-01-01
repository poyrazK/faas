package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// soldStranger signs up by itself. The address is stable, so repeated runs
// make one customer; its free runs start again because the agent is new.
const soldStranger = "e2e-agents-sold-stranger@example.com"

// stranger (ADR-20261227203000): somebody the seller has never met signs up on
// the public page, uses the free runs, is refused a paid one, is approved, and
// pays for it.
//
// The journey reads no mailbox, so it signs in with an Auth app. The emailed
// link takes the same way from there on. The account's page comes back
// afterwards.
func (j *agentsSoldJourney) stranger(t *testing.T) {
	skipHidden(t, hiddenCapabilities(t, j.tg), "application-auth")
	auth, password := j.strangersAuthApp(t)
	page := j.openToStrangers(t, auth.app)
	seller := page.Query().Get("seller")

	listing := "/v1/customer-agents/public?seller=" + url.QueryEscape(seller)
	eventually(t, "the public page lists the agent", 3*time.Minute, 5*time.Second, func() (bool, string) {
		r := get(j.tg.api + listing)
		return r.status == http.StatusOK && strings.Contains(string(r.body), j.fixed.name) && strings.Contains(string(r.body), "/ui/sign-in?redirect_to="), r.String()
	})

	session := auth.post("/auth/v1/token?grant_type=password", map[string]string{"email": soldStranger, "password": password})
	token := str(jsonBody(t, session), "access_token")
	if session.status != http.StatusOK || token == "" {
		t.Fatalf("the stranger cannot sign in at the Auth app: status %d", session.status)
	}
	j.tg.addSensitive(token)
	v := &soldVisitor{tg: j.tg}
	ticket := v.do(http.MethodPost, "/signup/auth", map[string]string{"seller": seller, "access_token": token})
	link := str(jsonBody(t, ticket), "link")
	if ticket.status != http.StatusOK || link == "" {
		t.Fatalf("sign up with the Auth app: status %d %s", ticket.status, problemCode(ticket.body))
	}
	j.tg.addSensitive(link)
	if r := v.do(http.MethodPost, "/signup/link", map[string]string{"link": link}); r.status != http.StatusOK || str(jsonBody(t, r), "email") != soldStranger {
		t.Fatalf("the link names somebody else: status %d", r.status)
	}
	v.signIn(t, link)
	if r := (&soldVisitor{tg: j.tg}).do(http.MethodPost, "/session", map[string]string{"signup": link}); r.status != http.StatusConflict {
		t.Fatalf("the link signed in twice: status %d", r.status)
	}

	tenant := j.strangersTenant(t)
	hold := func() { j.offerCLI(t, "signup", "hold", tenant) } // an earlier run approved it
	hold()
	t.Cleanup(hold)

	free := func(which string) {
		if charge := v.run(t, j.fixed.name); num(charge, "amount_millicents") != 0 {
			t.Fatalf("the %s run was charged: %s", which, compact(charge))
		}
	}
	free("trial")
	v.rate(t, j)
	// The run the plan includes waits for an approval too: which runs are
	// included is known only when they finish.
	start := map[string]any{"inputs": map[string]any{"note": "stranger", "exit": 0}}
	if r := v.do(http.MethodPost, "/self/agents/"+j.fixed.name+"/runs", start); r.status != http.StatusPaymentRequired || problemCode(r.body) != "agent_payment_required" {
		t.Fatalf("a paid run before a card or an approval: %s", r)
	}
	j.offerCLI(t, "signup", "approve", tenant)
	free("included")
	if charge := v.run(t, j.fixed.name); num(charge, "amount_millicents") != soldPriceMillicents {
		t.Fatalf("the paid run's charge = %s, want %d millicents", compact(charge), soldPriceMillicents)
	}
}

// strangersAuthApp makes an Auth app that confirms addresses, with one user.
func (j *agentsSoldJourney) strangersAuthApp(t *testing.T) (*authJourney, string) {
	t.Helper()
	a := &authJourney{tg: j.tg, app: j.tg.app(t, "sold-auth"), database: j.tg.slug("sold-auth-db")}
	a.base = j.tg.appURL(a.app)
	password := "Journey-" + j.tg.runID + "-Battery-Staple-9"
	j.tg.addSensitive(password)
	t.Cleanup(func() { a.cleanupDatabase(t) })
	t.Cleanup(func() { a.cleanupApp(t) })
	a.createDatabase(t)
	j.tg.runWithEnvOK(t, applicationAuthCLI, 25*time.Minute, "auth", "create", a.app, "--database", a.database, "--site-url", "https://example.com", "--disable-signup")
	key := str(object(t, j.tg.runWithEnvOK(t, applicationAuthCLI, 5*time.Minute, "auth", "admin-key", "create", a.app, "--scopes", "users:write", "--expires-in", "1").stdout), "key")
	j.tg.addSensitive(key)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"users": []any{map[string]any{"email": soldStranger, "password_hash": string(hash), "email_confirmed": true}}})
	eventually(t, "the Auth app takes the user", 5*time.Minute, 10*time.Second, func() (bool, string) {
		r := send(http.MethodPost, a.base+"/admin/v1/users/import", map[string]string{"Authorization": "Bearer " + key, "Content-Type": "application/json"}, body)
		return r.status == http.StatusOK, j.tg.redact(r.String())
	})
	return a, password
}

// openToStrangers opens the account's page with the fixed-price agent's plan
// and returns its address.
func (j *agentsSoldJourney) openToStrangers(t *testing.T, auth string) *url.URL {
	t.Helper()
	path := "/v1/account/agent-page"
	before := j.tg.apiCall(http.MethodGet, path, nil, j.tg.token)
	if before.status != http.StatusOK {
		t.Fatalf("read the page: %s", before)
	}
	if str(jsonBody(t, before), "domain") != "" {
		t.Skip("the account's page is on its own domain; the journey opens Gregale's")
	}
	public := field(jsonBody(t, before), "public")
	t.Cleanup(func() {
		doc := jsonBody(t, j.tg.apiCall(http.MethodGet, path, nil, j.tg.token))
		restore := map[string]any{"seller_name": str(doc, "seller_name"), "home_url": str(doc, "home_url"), "accent_color": str(doc, "accent_color")}
		if public != nil {
			restore["public"] = public
		}
		if r := j.tg.apiCall(http.MethodPut, path, restore, j.tg.token); r.status != http.StatusOK {
			t.Errorf("restore the account's page: %s", r)
		}
	})
	name := "e2e-sold"
	if public != nil {
		name = str(public, "slug")
	}
	doc := j.offerCLI(t, "page", "set", "--public-name", name, "--signup-plan", j.fixed.plan(), "--auth-app", auth)
	address, err := url.Parse(str(doc, "public_url"))
	if err != nil || address.Query().Get("seller") != name {
		t.Fatalf("public page = %s", compact(doc))
	}
	return address
}

func (j *agentsSoldJourney) strangersTenant(t *testing.T) string {
	t.Helper()
	doc := j.offerCLI(t, "signup", "list")
	for _, c := range issueObjects(field(doc, "items")) {
		if str(c, "name") == soldStranger {
			return str(c, "tenant_id")
		}
	}
	t.Fatalf("the seller does not see who signed up: %s", compact(doc))
	return ""
}

// soldVisitor is a browser on the page.
type soldVisitor struct {
	tg           *target
	cookie, csrf string
	last         string // the last run
}

func (v *soldVisitor) do(method, path string, body any) httpResult {
	headers := map[string]string{}
	if v.cookie != "" {
		headers["Cookie"], headers["X-Gregale-CSRF"] = v.cookie, v.csrf
	}
	if body == nil {
		return fetch(method, v.tg.api+"/v1/customer-agents"+path, headers)
	}
	headers["Content-Type"] = "application/json"
	raw, _ := json.Marshal(body)
	return send(method, v.tg.api+"/v1/customer-agents"+path, headers, raw)
}

func (v *soldVisitor) signIn(t *testing.T, link string) {
	t.Helper()
	r := v.do(http.MethodPost, "/session", map[string]string{"signup": link})
	if r.status != http.StatusCreated {
		t.Fatalf("use the link: status %d %s", r.status, problemCode(r.body))
	}
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == soldPageCookie {
			v.cookie = c.Name + "=" + c.Value
			v.tg.addSensitive(c.Value)
		}
	}
	if v.csrf = str(jsonBody(t, r), "csrf_token"); v.cookie == "" || v.csrf == "" {
		t.Fatal("the page's session has no cookie or token")
	}
	v.tg.addSensitive(v.csrf)
}

// run starts a run on the page, waits until it is charged and returns the
// charge the visitor sees.
func (v *soldVisitor) run(t *testing.T, agent string) any {
	t.Helper()
	var id string
	eventually(t, "the visitor's run accepted", agentToolsRunWait, 5*time.Second, func() (bool, string) {
		r := v.do(http.MethodPost, "/self/agents/"+agent+"/runs", map[string]any{"inputs": map[string]any{"note": "stranger", "exit": 0}})
		if r.status == http.StatusTooManyRequests && problemCode(r.body) == "agent_starts_busy" {
			return false, r.String()
		}
		if r.status != http.StatusAccepted {
			t.Fatalf("start a run on the page: %s", r)
		}
		id = str(jsonBody(t, r), "id")
		return true, ""
	})
	var run map[string]any
	eventually(t, "the visitor's run finished and charged", agentToolsRunWait+soldChargeWait, 5*time.Second, func() (bool, string) {
		run = jsonBody(t, v.do(http.MethodGet, "/self/agent-runs/"+id, nil))
		return str(run, "finished_at") != "" && field(run, "charge") != nil, compact(run)
	})
	if str(run, "state") != "succeeded" {
		t.Fatalf("the run ended %s: %s", str(run, "state"), compact(run))
	}
	v.last = id
	return field(run, "charge")
}

// rate rates the visitor's last run, and the seller reads it; it does nothing
// while ratings are off for the account.
func (v *soldVisitor) rate(t *testing.T, j *agentsSoldJourney) {
	t.Helper()
	path := "/self/agent-runs/" + v.last
	if can, _ := field(jsonBody(t, v.do(http.MethodGet, path, nil)), "can_rate").(bool); !can {
		t.Log("ratings are off for the account: not rated")
		return
	}
	comment := "journey " + j.tg.runID
	if r := v.do(http.MethodPut, path+"/rating", map[string]any{"positive": false, "comment": comment}); r.status != http.StatusOK {
		t.Fatalf("rate a run: %s", r)
	}
	doc := j.offerCLI(t, "rating", "list", j.fixed.name)
	for _, item := range issueObjects(field(doc, "items")) {
		if str(item, "run_id") == v.last && str(item, "comment") == comment {
			return
		}
	}
	t.Fatalf("the seller does not see the rating: %s", compact(doc))
}
