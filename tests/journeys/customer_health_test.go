package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// customerHealthRef is a stable customer, so repeated runs reuse it.
const customerHealthRef = "e2e-customer-health"

var customerHealthBands = map[string]bool{"healthy": true, "at_risk": true, "critical": true, "unknown": true}

// TestCustomerHealth is the customer health score journey
// (ADR-20261220191127): the owner reads a customer's score in the overview
// and ranks its customers by it, and the customer reads its own score with a
// tenant token, without the owner's margin.
//
// The score is computed hourly, so a customer added by this run is unknown
// until the next pass; the journey checks the shape of whatever the pass has
// stored. It skips while Customer 360 or the customer-health capability is
// not released to the account.
func TestCustomerHealth(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &customerHealthJourney{tg: tg}
	s := newStory(t)
	if !s.step("customer_exists", j.customer) {
		return
	}
	if !s.step("overview_carries_health_score", j.overview) {
		return
	}
	s.check("ranking_sorts_by_health", j.ranking)
	if !s.step("tenant_token", j.mintToken) {
		return
	}
	s.check("customer_reads_own_score", j.self)
	s.check("other_scope_is_refused", j.otherScope)
}

type customerHealthJourney struct {
	tg            *target
	tenant, token string
}

func (j *customerHealthJourney) customer(t *testing.T) {
	res := j.tg.run(t, time.Minute, "api", "tenant", "add", "--external-ref", customerHealthRef, "--name", "E2E customer health")
	if strings.Contains(res.problem(), "no such API route") {
		t.Skip("API monetization is not released to this account (platform flag api_monetization)")
	}
	if res.exit != 0 {
		t.Fatalf("tenant add: %s", res.problem())
	}
	if j.tenant = str(object(t, res.stdout), "id"); j.tenant == "" {
		t.Fatalf("tenant add printed no id: %s", res.stdout)
	}
}

// overview: the owner's view has a score in 0..100, a known band, reasons
// and a trend. Without the part, the capability is off.
func (j *customerHealthJourney) overview(t *testing.T) {
	res := j.tg.apiCall(http.MethodGet, "/v1/account/customers/"+j.tenant, nil, j.tg.token)
	if res.status == http.StatusNotFound {
		t.Skip("Customer 360 is not released to this account (platform flag customer_360)")
	}
	if res.status != http.StatusOK {
		t.Fatalf("customer overview: %s", res)
	}
	doc := jsonBody(t, res)
	health, ok := field(doc, "health_score").(map[string]any)
	if !ok {
		t.Skip("the health score is not released to this account (platform flag customer_health), or the API predates ADR-20261220191127")
	}
	j.checkScore(t, health)
	if _, ok := field(health, "trend").([]any); !ok {
		t.Fatalf("health_score has no trend list: %s", compact(health))
	}
}

func (j *customerHealthJourney) checkScore(t *testing.T, health map[string]any) {
	t.Helper()
	score := num(health, "score")
	if score < 0 || score > 100 || !customerHealthBands[str(health, "band")] {
		t.Fatalf("score or band out of range: %s", compact(health))
	}
	if _, ok := field(health, "reasons").([]any); !ok {
		t.Fatalf("no reasons list: %s", compact(health))
	}
	if str(health, "band") != "unknown" && str(health, "computed_at") == "" {
		t.Fatalf("a scored customer has no computed_at: %s", compact(health))
	}
}

// ranking: sort=health is accepted, scored customers come lowest first and
// unscored ones last.
func (j *customerHealthJourney) ranking(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "ranking", "list", "--sort", "health", "--limit", "100").stdout)
	if str(doc, "sort") != "health" {
		t.Fatalf("ranking sort is not health: %s", compact(doc))
	}
	last, unscored := -1.0, false
	for _, c := range issueObjects(field(doc, "customers")) {
		health, ok := field(c, "health").(map[string]any)
		if !ok {
			unscored = true
			continue
		}
		if score := num(health, "score"); unscored || score < last {
			t.Fatalf("ranking is not lowest score first with unscored customers last: %s", compact(doc))
		} else {
			last = score
		}
	}
}

func (j *customerHealthJourney) mintToken(t *testing.T) {
	j.token = j.mint(t, "platform_tenant:health:read")
}

func (j *customerHealthJourney) mint(t *testing.T, scope string) string {
	res := j.tg.apiCall(http.MethodPost, "/v1/account/platform-tenants/"+j.tenant+"/access-tokens", map[string]any{
		"name": "customer-health-journey-" + j.tg.runID, "scopes": []string{scope},
	}, j.tg.token)
	if res.status != http.StatusCreated {
		t.Fatalf("mint tenant token with %s: %s", scope, res)
	}
	token := str(jsonBody(t, res), "token")
	if token == "" {
		t.Fatal("tenant token response carried no token")
	}
	j.tg.addSensitive(token)
	return token
}

// self: the customer's own view names it, has no trend and never mentions
// the owner's margin.
func (j *customerHealthJourney) self(t *testing.T) {
	res := j.tg.apiCall(http.MethodGet, "/v1/platform-tenant-self/health", nil, j.token)
	if res.status != http.StatusOK {
		t.Fatalf("self health: %s", res)
	}
	if body := string(res.body); strings.Contains(body, "margin") || strings.Contains(body, "trend") {
		t.Fatalf("the customer's view carries owner data: %s", body)
	}
	doc := jsonBody(t, res)
	if str(doc, "tenant_id") != j.tenant {
		t.Fatalf("self health is not for %s: %s", j.tenant, compact(doc))
	}
	j.checkScore(t, doc)
}

func (j *customerHealthJourney) otherScope(t *testing.T) {
	other := j.mint(t, "platform_tenant:usage:read")
	if res := j.tg.apiCall(http.MethodGet, "/v1/platform-tenant-self/health", nil, other); res.status != http.StatusForbidden {
		t.Fatalf("a token without platform_tenant:health:read read the score: %s", res)
	}
}
