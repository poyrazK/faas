package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The journey's plans and customer are stable, like the Customer 360
// journey's, so repeated runs reuse them instead of filling the account's
// plan and tenant lists. Each run makes three self-service changes; a tenant
// may make ten per UTC day (api.PlatformTenantSelfServePlanChangesPerDay).
const (
	tenantUpgradeRef   = "e2e-tenant-upgrade"
	tenantUpgradeSmall = "e2e-upgrade-small"
	tenantUpgradeLarge = "e2e-upgrade-large"
)

// TestTenantUpgrade is the tenant upgrade journey (ADR-20261219084814): a
// platform owner offers plans its customers pick themselves, and a customer
// moves between them with its own token and through the hosted page.
//
// Steps: rank two plans, put the customer on the small one, mint a tenant
// token with the plan scopes, the customer reads its plan and the offer,
// upgrades (applies now, recorded as self_serve), downgrades (scheduled for
// the next UTC month), cancels the downgrade by picking its current plan,
// and the owner's hosted-page link lists the same plans without a login.
// It skips while API monetization is not released to the account.
func TestTenantUpgrade(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &tenantUpgradeJourney{tg: tg}
	// An API that predates ADR-20261219084814 has no hosted plan list; a
	// newer one answers 404 "Upgrade link invalid" for the missing token.
	if probe := fetch(http.MethodGet, j.tg.api+"/v1/platform-tenant-upgrade/plans", nil); probe.status == http.StatusNotFound &&
		!strings.Contains(string(probe.body), "Upgrade link invalid") {
		t.Skip("tenant plan changes are not deployed: the API predates ADR-20261219084814")
	}
	s := newStory(t)

	if !s.step("plans_ranked", j.rankPlans) {
		return
	}
	if !s.step("customer_on_small_plan", j.customerOnSmall) {
		return
	}
	if !s.step("tenant_token", j.mintToken) {
		return
	}
	s.check("offer_lists_ranked_plans", j.offer)
	if !s.step("upgrade_applies_now", j.upgrade) {
		return
	}
	s.check("upgrade_recorded_as_self_serve", j.history)
	if !s.step("downgrade_waits_for_next_month", j.downgrade) {
		return
	}
	s.check("cancel_by_picking_current_plan", j.cancel)
	s.check("hosted_page_lists_plans", j.hostedPage)
}

type tenantUpgradeJourney struct {
	tg            *target
	small, large  string // plan IDs
	tenant, token string
}

// rankPlans makes sure both plans exist and ranks them small < large with
// the two lowest ranks no other plan of the account uses.
func (j *tenantUpgradeJourney) rankPlans(t *testing.T) {
	res := j.tg.run(t, time.Minute, "api", "tenant", "plan", "list")
	if strings.Contains(res.problem(), "no such API route") {
		t.Skip("API monetization is not released to this account (platform flag api_monetization)")
	}
	if res.exit != 0 {
		t.Fatalf("plan list: %s", res.problem())
	}
	plans := tenantUpgradePlans(t, res.stdout)
	used := map[int]bool{}
	for _, p := range plans {
		name := str(p, "name")
		if name == tenantUpgradeSmall || name == tenantUpgradeLarge {
			continue
		}
		if r := int(num(p, "self_serve_rank")); r > 0 {
			used[r] = true
		}
	}
	var free []int
	for r := 1; r <= 20 && len(free) < 2; r++ {
		if !used[r] {
			free = append(free, r)
		}
	}
	if len(free) < 2 {
		t.Skip("the account's other plans use every self-serve rank but one")
	}
	for _, spec := range []struct{ name, price, included, perDay string }{
		{tenantUpgradeSmall, "100", "1000", "1000"},
		{tenantUpgradeLarge, "80", "100000", "100000"},
	} {
		if tenantUpgradePlanID(plans, spec.name) == "" {
			j.tg.ok(t, time.Minute, "api", "tenant", "plan", "create", "--name", spec.name, "--price-millicents", spec.price,
				"--included-units", spec.included, "--max-requests-per-minute", "60", "--max-requests-per-day", spec.perDay)
		}
		// Unrank first so the new ranks never collide with the old ones.
		j.tg.ok(t, time.Minute, "api", "tenant", "plan", "update", "--plan", spec.name, "--self-serve-rank", "none")
	}
	j.tg.ok(t, time.Minute, "api", "tenant", "plan", "update", "--plan", tenantUpgradeSmall, "--self-serve-rank", strconv.Itoa(free[0]))
	j.tg.ok(t, time.Minute, "api", "tenant", "plan", "update", "--plan", tenantUpgradeLarge, "--self-serve-rank", strconv.Itoa(free[1]))
	plans = tenantUpgradePlans(t, j.tg.ok(t, time.Minute, "api", "tenant", "plan", "list").stdout)
	if j.small, j.large = tenantUpgradePlanID(plans, tenantUpgradeSmall), tenantUpgradePlanID(plans, tenantUpgradeLarge); j.small == "" || j.large == "" {
		t.Fatalf("plan list lacks the journey's plans: %s", compact(plans))
	}
}

// customerOnSmall adds the stable customer and has the owner put it on the
// small plan, which also cancels a downgrade an earlier run left pending.
func (j *tenantUpgradeJourney) customerOnSmall(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", tenantUpgradeRef, "--name", "E2E tenant upgrade").stdout)
	if j.tenant = str(doc, "id"); j.tenant == "" {
		t.Fatalf("tenant add printed no id: %s", compact(doc))
	}
	if str(doc, "status") == "suspended" {
		j.tg.ok(t, time.Minute, "api", "tenant", "resume", "--id", j.tenant)
	}
	j.tg.ok(t, time.Minute, "api", "tenant", "plan", "set", "--id", j.tenant, "--plan", tenantUpgradeSmall)
}

func (j *tenantUpgradeJourney) mintToken(t *testing.T) {
	res := j.tg.apiCall(http.MethodPost, "/v1/account/platform-tenants/"+j.tenant+"/access-tokens", map[string]any{
		"name":   "tenant-upgrade-journey-" + j.tg.runID,
		"scopes": []string{"platform_tenant:plan:read", "platform_tenant:plan:manage"},
	}, j.tg.token)
	if res.status != http.StatusCreated {
		t.Fatalf("mint tenant token: %s", res)
	}
	if j.token = str(jsonBody(t, res), "token"); j.token == "" {
		t.Fatal("tenant token response carried no token")
	}
	j.tg.addSensitive(j.token)
}

// offer: the customer sees its current plan and both ranked plans, and
// never the AI markup.
func (j *tenantUpgradeJourney) offer(t *testing.T) {
	doc := j.selfPlan(t)
	if str(doc, "current.id") != j.small || field(doc, "can_change") != true {
		t.Fatalf("current plan is not %s or cannot change: %s", j.small, compact(doc))
	}
	offered := map[string]bool{}
	for _, p := range issueObjects(field(doc, "offered")) {
		offered[str(p, "id")] = true
		if _, ok := p["ai_markup_basis_points"]; ok {
			t.Errorf("an offered plan shows the AI markup: %s", compact(p))
		}
	}
	if !offered[j.small] || !offered[j.large] {
		t.Fatalf("offer lacks the ranked plans %s and %s: %s", j.small, j.large, compact(doc))
	}
}

func (j *tenantUpgradeJourney) upgrade(t *testing.T) {
	change := j.change(t, j.large)
	if str(change, "kind") != "upgrade" {
		t.Fatalf("small to large is not an upgrade: %s", compact(change))
	}
	if at, err := time.Parse(time.RFC3339, str(change, "effective_from")); err != nil || at.After(time.Now().Add(2*time.Minute)) {
		t.Fatalf("an upgrade applies from the next minute: %s", compact(change))
	}
	if doc := j.selfPlan(t); str(doc, "current.id") != j.large || field(doc, "pending_change") != nil {
		t.Fatalf("after the upgrade the current plan is not %s, or a change is pending: %s", j.large, compact(doc))
	}
}

// history: the owner sees the upgrade in the tenant's assignments with its
// source.
func (j *tenantUpgradeJourney) history(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "plan", "history", "--id", j.tenant).stdout)
	rows := issueObjects(field(doc, "assignments"))
	if len(rows) == 0 || str(rows[0], "plan_id") != j.large || str(rows[0], "source") != "self_serve" {
		t.Fatalf("newest assignment is not the self-serve upgrade to %s: %s", j.large, compact(doc))
	}
}

func (j *tenantUpgradeJourney) downgrade(t *testing.T) {
	change := j.change(t, j.small)
	now := time.Now().UTC()
	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	at, err := time.Parse(time.RFC3339, str(change, "effective_from"))
	if str(change, "kind") != "downgrade" || err != nil || !at.Equal(nextMonth) {
		t.Fatalf("large to small is not a downgrade from %s: %s", nextMonth.Format(time.RFC3339), compact(change))
	}
	doc := j.selfPlan(t)
	if str(doc, "current.id") != j.large || str(doc, "pending_change.plan_id") != j.small || str(doc, "pending_change.kind") != "downgrade" {
		t.Fatalf("the downgrade is not pending on the large plan: %s", compact(doc))
	}
}

func (j *tenantUpgradeJourney) cancel(t *testing.T) {
	if change := j.change(t, j.large); str(change, "kind") != "cancel" {
		t.Fatalf("picking the current plan did not cancel the downgrade: %s", compact(change))
	}
	if doc := j.selfPlan(t); str(doc, "current.id") != j.large || field(doc, "pending_change") != nil {
		t.Fatalf("a change is still pending after the cancel: %s", compact(doc))
	}
}

// hostedPage: the owner's link opens the page and its plan list without a
// login, for this customer only.
func (j *tenantUpgradeJourney) hostedPage(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "plan", "link", "--id", j.tenant).stdout)
	link := str(doc, "url")
	u, err := url.Parse(link)
	if err != nil || u.Query().Get("token") == "" {
		t.Fatalf("link has no token: %s", compact(doc))
	}
	j.tg.addSensitive(u.Query().Get("token"))
	if page := fetch(http.MethodGet, link, nil); page.status != http.StatusOK || !strings.Contains(page.header.Get("Content-Type"), "text/html") {
		t.Fatalf("hosted page: %s", page)
	}
	res := fetch(http.MethodGet, j.tg.api+"/v1/platform-tenant-upgrade/plans?token="+url.QueryEscape(u.Query().Get("token")), nil)
	if res.status != http.StatusOK {
		t.Fatalf("hosted page plans: %s", res)
	}
	plans := jsonBody(t, res)
	if str(plans, "current.id") != j.large {
		t.Fatalf("hosted page shows another current plan than %s: %s", j.large, compact(plans))
	}
	if bad := fetch(http.MethodGet, j.tg.api+"/v1/platform-tenant-upgrade/plans?token=tup1.forged", nil); bad.status == http.StatusOK {
		t.Fatalf("a forged token opened the plan list: %s", bad)
	}
}

func (j *tenantUpgradeJourney) selfPlan(t *testing.T) map[string]any {
	t.Helper()
	res := fetch(http.MethodGet, j.tg.api+"/v1/platform-tenant-self/plan", map[string]string{"Authorization": "Bearer " + j.token})
	if res.status != http.StatusOK {
		t.Fatalf("GET /v1/platform-tenant-self/plan: %s", res)
	}
	return jsonBody(t, res)
}

func (j *tenantUpgradeJourney) change(t *testing.T, planID string) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"plan_id": planID})
	res := send(http.MethodPost, j.tg.api+"/v1/platform-tenant-self/plan-changes", map[string]string{
		"Authorization": "Bearer " + j.token, "Content-Type": "application/json"}, body)
	if res.status == http.StatusTooManyRequests && strings.Contains(string(res.body), "platform_tenant_plan_change_limit") {
		t.Skipf("the journey's customer used its %d plan changes for today; rerun tomorrow (UTC)", 10)
	}
	if res.status != http.StatusOK {
		t.Fatalf("POST /v1/platform-tenant-self/plan-changes %s: %s", planID, res)
	}
	return jsonBody(t, res)
}

func tenantUpgradePlans(t *testing.T, out []byte) []map[string]any {
	t.Helper()
	return issueObjects(field(object(t, out), "plans"))
}

func tenantUpgradePlanID(plans []map[string]any, name string) string {
	for _, p := range plans {
		if str(p, "name") == name {
			return str(p, "id")
		}
	}
	return ""
}
