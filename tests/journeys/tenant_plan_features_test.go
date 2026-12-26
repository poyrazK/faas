package journeys

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The features, plans and customer are stable, so repeated runs reuse them
// instead of filling the account's lists. Each run makes one self-service
// plan change; a customer may make ten per UTC day.
const (
	planFeatureKey     = "e2e-exports"
	planFeatureName    = "E2E CSV exports"
	planFeaturePrivate = "e2e-private"
	planFeatureRef     = "e2e-plan-features"
	planFeatureSmall   = "e2e-features-small"
	planFeatureLarge   = "e2e-features-large"
	featuresHeader     = "X-Faas-Platform-Tenant-Features"
)

var upgradeTokenRe = regexp.MustCompile(`tup1\.[A-Za-z0-9_.%-]+`)

// TestTenantPlanFeatures is the plan features journey
// (ADR-20261221215854): an owner makes a path of its app need a feature that
// only the bigger plan includes. The customer on the small plan is refused
// with a link, a grant lets it in for a while, and the plan change behind the
// link unlocks the path without a change to the app.
//
// It skips while API monetization is not released to the account, or the API
// predates plan features.
func TestTenantPlanFeatures(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &planFeaturesJourney{tg: tg}
	s := newStory(t)
	if !s.step("features_named", j.nameFeatures) {
		return
	}
	j.app = tg.app(t, "planfeat")
	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"plans_list_features", j.listOnPlans},
		{"customer_on_small_plan", j.customerOnSmall},
		{"app_deployed", j.deploy},
		{"customer_calls_app", j.customerCalls},
		{"path_needs_feature", j.requireFeature},
		{"locked_path_refuses_with_link", j.locked},
	}
	for _, step := range steps {
		if !s.step(step.name, step.run) {
			return
		}
	}
	s.check("other_paths_stay_open", j.otherPaths)
	s.check("customer_reads_own_features", j.selfFeatures)
	s.check("refusals_are_an_upgrade_signal", j.upgradeSignal)
	s.check("grant_unlocks_until_revoked", j.grant)
	s.check("upgrade_page_names_features", j.upgradePage)
	if !s.step("upgrade_unlocks_path", j.upgrade) {
		return
	}
	s.check("upgrade_ends_the_signal", j.signalEnds)
	s.check("used_feature_cannot_be_deleted", j.deleteInUse)
}

type planFeaturesJourney struct {
	tg               *target
	app, base        string
	tenant, key      string
	large            string // plan ID
	link             string // the refusal's upgrade_url
	linkToken, token string
	signalled        bool // the owner saw the upgrade signal
}

func (j *planFeaturesJourney) cli(t *testing.T, args ...string) map[string]any {
	t.Helper()
	return object(t, j.tg.ok(t, time.Minute, append([]string{"api", "tenant"}, args...)...).stdout)
}

func (j *planFeaturesJourney) nameFeatures(t *testing.T) {
	res := j.tg.run(t, time.Minute, "api", "tenant", "feature", "list")
	if strings.Contains(res.problem(), "no such API route") {
		t.Skip("API monetization is not released to this account (platform flag api_monetization), or the API predates ADR-20261221215854")
	}
	if res.exit != 0 {
		t.Fatalf("feature list: %s", res.problem())
	}
	have := map[string]bool{}
	for _, f := range issueObjects(field(object(t, res.stdout), "features")) {
		have[str(f, "key")] = true
	}
	for key, name := range map[string]string{planFeatureKey: planFeatureName, planFeaturePrivate: "E2E private deal"} {
		if !have[key] {
			j.cli(t, "feature", "create", "--feature", key, "--name", name)
		}
	}
}

// listOnPlans ranks both plans above every other plan of the account, so the
// large one is the only bigger plan and only it can explain an upgrade link.
// The tenant upgrade journey takes the lowest free ranks.
func (j *planFeaturesJourney) listOnPlans(t *testing.T) {
	plans := issueObjects(field(j.cli(t, "plan", "list"), "plans"))
	ids, highest := map[string]string{}, 0
	for _, p := range plans {
		name := str(p, "name")
		if name == planFeatureSmall || name == planFeatureLarge {
			ids[name] = str(p, "id")
			continue
		}
		highest = max(highest, int(num(p, "self_serve_rank")))
	}
	if highest > 18 {
		t.Skipf("another plan of the account has self-serve rank %d; the journey needs 19 and 20", highest)
	}
	for _, spec := range []struct {
		name, features string
		rank           int
	}{{planFeatureSmall, "none", 19}, {planFeatureLarge, planFeatureKey, 20}} {
		if ids[spec.name] == "" {
			j.cli(t, "plan", "create", "--name", spec.name, "--currency", "USD", "--price-millicents", "0")
		}
		doc := j.cli(t, "plan", "update", "--plan", spec.name, "--features", spec.features, "--self-serve-rank", strconv.Itoa(spec.rank))
		if ids[spec.name] = str(doc, "id"); ids[spec.name] == "" {
			t.Fatalf("plan update printed no id: %s", compact(doc))
		}
	}
	j.large = ids[planFeatureLarge]
}

// customerOnSmall puts the customer on the small plan with no grant left
// from an earlier run.
func (j *planFeaturesJourney) customerOnSmall(t *testing.T) {
	doc := j.cli(t, "add", "--external-ref", planFeatureRef, "--name", "E2E plan features")
	if j.tenant = str(doc, "id"); j.tenant == "" {
		t.Fatalf("tenant add printed no id: %s", compact(doc))
	}
	if str(doc, "status") == "suspended" {
		j.cli(t, "resume", "--id", j.tenant)
	}
	j.cli(t, "plan", "set", "--id", j.tenant, "--plan", planFeatureSmall)
	for _, g := range issueObjects(field(j.cli(t, "feature", "get", "--id", j.tenant), "grants")) {
		j.cli(t, "feature", "revoke", "--id", j.tenant, "--feature", str(g, "feature"))
	}
	eventually(t, "the small plan is in effect", 3*time.Minute, 5*time.Second, func() (bool, string) {
		doc := j.cli(t, "feature", "get", "--id", j.tenant)
		allowed, _ := planFeature(doc, planFeatureKey)
		return field(doc, "restricted") == true && !allowed, compact(doc)
	})
}

func (j *planFeaturesJourney) deploy(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/plan-features")); err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	j.tg.deploy(t, j.app, "--path", dir)
	j.base = j.tg.appURL(j.app)
	j.tg.ok(t, time.Minute, "app", j.app, "--consumer-auth-mode", "required", "--platform-tenant-required")
}

// customerCalls gives the customer a key and waits until the app sees it as
// a customer without features.
func (j *planFeaturesJourney) customerCalls(t *testing.T) {
	doc := object(t, j.tg.ok(t, time.Minute, "api", "consumer", "create", j.app, "--external-ref", planFeatureRef, "--name", "E2E plan features").stdout)
	consumer := str(doc, "id")
	if consumer == "" {
		t.Fatalf("consumer create printed no id: %s", compact(doc))
	}
	j.cli(t, "consumer", "link", "--id", j.tenant, "--consumer-id", consumer)
	j.key = str(object(t, j.tg.ok(t, time.Minute, "api", "consumer", "key", "create", j.app, consumer, "--name", "plan-features-journey", "--scopes", "read").stdout), "key")
	if j.key == "" {
		t.Fatal("consumer key create returned no key")
	}
	j.tg.addSensitive(j.key)
	eventually(t, "the app sees the customer without features", 3*time.Minute, 3*time.Second, func() (bool, string) {
		r := j.call("/exports/all.csv", nil)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc := jsonBody(t, r)
		return str(doc, "tenant") == j.tenant && str(doc, "features") == "-", r.String()
	})
}

func (j *planFeaturesJourney) requireFeature(t *testing.T) {
	doc := j.cli(t, "route", "create", "--app", j.app, "--path", "/exports/**", "--feature", planFeatureKey)
	if str(doc, "route.feature") != planFeatureKey || str(doc, "route.path") != "/exports/**" {
		t.Fatalf("route create: %s", compact(doc))
	}
}

// locked: the gateway refuses the path, says which feature is missing and
// links to the plan that has it.
func (j *planFeaturesJourney) locked(t *testing.T) {
	start := time.Now()
	r := j.untilLocked(t, "the path needs the feature")
	t.Logf("metric plan_feature_route_live_s=%.1f", time.Since(start).Seconds())
	doc := jsonBody(t, r)
	if str(doc, "feature") != planFeatureKey {
		t.Errorf("the refusal does not name %s: %s", planFeatureKey, r)
	}
	j.link = str(doc, "upgrade_url")
	u, err := url.Parse(j.link)
	if err != nil || u.Query().Get("token") == "" {
		t.Fatalf("the refusal has no upgrade link: %s", r)
	}
	j.linkToken = u.Query().Get("token")
	j.tg.addSensitive(j.linkToken)
}

// otherPaths: only the named path is locked, and a client cannot tell the
// app or the gateway that it has a feature.
func (j *planFeaturesJourney) otherPaths(t *testing.T) {
	forged := map[string]string{featuresHeader: planFeatureKey}
	r := j.call("/reports", forged)
	if r.status != http.StatusOK || str(jsonBody(t, r), "features") != "-" {
		t.Errorf("open path with a forged header: %s", r)
	}
	if r := j.call("/exports/all.csv", forged); !isLocked(r) {
		t.Errorf("locked path with a forged header: %s", r)
	}
}

// selfFeatures: the customer sees what it lacks and could buy, with its own
// token.
func (j *planFeaturesJourney) selfFeatures(t *testing.T) {
	if j.tg.token == "" {
		t.Skip("minting a tenant token needs an API key (GREGALE_E2E_TOKEN)")
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/account/platform-tenants/"+j.tenant+"/access-tokens", map[string]any{
		"name": "plan-features-journey-" + j.tg.runID, "scopes": []string{"platform_tenant:plan:read"}}, j.tg.token)
	if res.status != http.StatusCreated {
		t.Fatalf("mint tenant token: %s", res)
	}
	if j.token = str(jsonBody(t, res), "token"); j.token == "" {
		t.Fatal("tenant token response carried no token")
	}
	j.tg.addSensitive(j.token)
	doc := j.self(t)
	if allowed, listed := planFeature(doc, planFeatureKey); !listed || allowed || field(doc, "restricted") != true {
		t.Errorf("on the small plan %s should be on offer, not included: %s", planFeatureKey, compact(doc))
	}
	if allowed, _ := planFeature(doc, planFeaturePrivate); allowed {
		t.Errorf("the customer has %s, which no journey plan includes: %s", planFeaturePrivate, compact(doc))
	}
}

// upgradeSignals reads the owner's view of what the customer was refused
// (ADR-20261223121500); false while the capability is off or the API
// predates it.
func (j *planFeaturesJourney) upgradeSignals(t *testing.T) (map[string]any, bool) {
	t.Helper()
	res := j.tg.run(t, time.Minute, "api", "tenant", "overview", "--id", j.tenant)
	if res.exit != 0 {
		if strings.Contains(res.problem(), "no such API route") {
			return nil, false
		}
		t.Fatalf("tenant overview: %s", res.problem())
	}
	signal, ok := field(object(t, res.stdout), "upgrade_signal").(map[string]any)
	return signal, ok
}

// upgradeSignal: a customer that keeps asking for the locked path becomes an
// upgrade signal that names the large plan, and ranks above customers that
// were refused nothing.
func (j *planFeaturesJourney) upgradeSignal(t *testing.T) {
	if _, ok := j.upgradeSignals(t); !ok {
		t.Skip("upgrade signals are not released to this account (platform flags customer_360, upgrade_signals), or the API predates ADR-20261223121500")
	}
	for range 20 {
		if r := j.call("/exports/all.csv", nil); !isLocked(r) {
			t.Fatalf("the path is not locked: %s", r)
		}
	}
	start := time.Now()
	eventually(t, "the owner sees an upgrade signal", 2*time.Minute, 3*time.Second, func() (bool, string) {
		signal, _ := j.upgradeSignals(t)
		return field(signal, "signal") == true && str(signal, "suggested_plan.plan_id") == j.large, compact(signal)
	})
	j.signalled = true
	t.Logf("metric upgrade_signal_visible_s=%.1f", time.Since(start).Seconds())
	refused := true
	for _, c := range issueObjects(field(j.cli(t, "ranking", "list", "--sort", "upgrade", "--limit", "100"), "customers")) {
		_, has := field(c, "upgrade_signal").(map[string]any)
		if has && !refused {
			t.Fatalf("a refused customer ranks below one refused nothing: %s", compact(c))
		}
		refused = has
		if str(c, "customer.id") == j.tenant && field(c, "upgrade_signal.signal") != true {
			t.Fatalf("the ranking does not mark the customer: %s", compact(c))
		}
	}
}

// signalEnds: refusals from before the new plan do not count.
func (j *planFeaturesJourney) signalEnds(t *testing.T) {
	if !j.signalled {
		t.Skip("no upgrade signal to end")
	}
	eventually(t, "the upgrade ends the signal", time.Minute, 3*time.Second, func() (bool, string) {
		signal, ok := j.upgradeSignals(t)
		return ok && field(signal, "signal") == false && num(signal, "refusals") == 0, compact(signal)
	})
}

func (j *planFeaturesJourney) grant(t *testing.T) {
	end := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	doc := j.cli(t, "feature", "grant", "--id", j.tenant, "--feature", planFeatureKey, "--expires", end)
	if field(doc, "active") != true || str(doc, "granted_by") == "" {
		t.Errorf("grant: %s", compact(doc))
	}
	j.untilOpen(t, "the grant opens the path")
	if j.token != "" {
		doc := j.self(t)
		if allowed, _ := planFeature(doc, planFeatureKey); !allowed || strings.Contains(compact(doc), "granted_by") {
			t.Errorf("the customer should see the feature, and not who granted it: %s", compact(doc))
		}
	}
	j.cli(t, "feature", "revoke", "--id", j.tenant, "--feature", planFeatureKey)
	j.untilLocked(t, "revoking the grant locks the path")
}

func (j *planFeaturesJourney) upgradePage(t *testing.T) {
	if page := fetch(http.MethodGet, j.link, nil); page.status != http.StatusOK || !strings.Contains(page.header.Get("Content-Type"), "text/html") {
		t.Fatalf("the refusal's link does not open the page: %s", page)
	}
	res := fetch(http.MethodGet, j.tg.api+"/v1/platform-tenant-upgrade/plans?token="+url.QueryEscape(j.linkToken), nil)
	if res.status != http.StatusOK {
		t.Fatalf("upgrade page plans: %s", res)
	}
	doc := jsonBody(t, res)
	for _, p := range issueObjects(field(doc, "offered")) {
		if str(p, "id") != j.large {
			continue
		}
		features := issueObjects(field(p, "features"))
		if len(features) != 1 || str(features[0], "key") != planFeatureKey || str(features[0], "name") != planFeatureName {
			t.Fatalf("the large plan does not name its feature: %s", compact(p))
		}
		return
	}
	t.Fatalf("the page does not offer the large plan: %s", compact(doc))
}

// upgrade picks the large plan as the page does, with the link's token
// alone. It starts at the next minute.
func (j *planFeaturesJourney) upgrade(t *testing.T) {
	body := []byte(compact(map[string]string{"token": j.linkToken, "plan_id": j.large}))
	res := send(http.MethodPost, j.tg.api+"/v1/platform-tenant-upgrade/plan-changes", map[string]string{"Content-Type": "application/json"}, body)
	if res.status == http.StatusTooManyRequests && strings.Contains(string(res.body), "platform_tenant_plan_change_limit") {
		t.Skip("the journey's customer used its plan changes for today; rerun tomorrow (UTC)")
	}
	if res.status != http.StatusOK || str(jsonBody(t, res), "kind") != "upgrade" {
		t.Fatalf("plan change through the link: %s", res)
	}
	from, err := time.Parse(time.RFC3339, str(jsonBody(t, res), "effective_from"))
	if err != nil {
		t.Fatalf("plan change has no effective_from: %s", res)
	}
	r := j.untilOpen(t, "the upgrade opens the path")
	t.Logf("metric plan_feature_unlock_after_effective_s=%.1f", time.Since(from).Seconds())
	if features := str(jsonBody(t, r), "features"); !slices.Contains(strings.Split(features, ","), planFeatureKey) {
		t.Errorf("the app is not told about the feature: %s", r)
	}
}

func (j *planFeaturesJourney) deleteInUse(t *testing.T) {
	res := j.tg.run(t, time.Minute, "api", "tenant", "feature", "delete", "--feature", planFeatureKey)
	if res.exit == 0 || res.problemCode() != "platform_tenant_feature_in_use" {
		t.Fatalf("deleting a feature in use: exit %d code %q: %s", res.exit, res.problemCode(), res.problem())
	}
}

func (j *planFeaturesJourney) call(path string, header map[string]string) httpResult {
	h := map[string]string{"Authorization": "Bearer " + j.key}
	for k, v := range header {
		h[k] = v
	}
	return fetch(http.MethodGet, j.base+path, h)
}

func (j *planFeaturesJourney) self(t *testing.T) map[string]any {
	t.Helper()
	res := j.tg.apiCall(http.MethodGet, "/v1/platform-tenant-self/features", nil, j.token)
	if res.status != http.StatusOK {
		t.Fatalf("GET /v1/platform-tenant-self/features: %s", res)
	}
	return jsonBody(t, res)
}

// untilOpen and untilLocked allow for the start of the next minute, when a
// plan takes effect, and the gateways' 30-second caches.
func (j *planFeaturesJourney) untilOpen(t *testing.T, what string) httpResult {
	t.Helper()
	return j.until(t, what, func(r httpResult) bool { return r.status == http.StatusOK })
}

func (j *planFeaturesJourney) untilLocked(t *testing.T, what string) httpResult {
	t.Helper()
	return j.until(t, what, isLocked)
}

func (j *planFeaturesJourney) until(t *testing.T, what string, done func(httpResult) bool) httpResult {
	t.Helper()
	var last httpResult
	eventually(t, what, 3*time.Minute, 2*time.Second, func() (bool, string) {
		last = j.call("/exports/all.csv", nil)
		// A refusal carries a working upgrade link; keep it out of the log.
		return done(last), upgradeTokenRe.ReplaceAllString(last.String(), "<upgrade token>")
	})
	return last
}

func isLocked(r httpResult) bool {
	return r.status == http.StatusForbidden && strings.Contains(string(r.body), `"tenant_feature_not_included"`)
}

// planFeature reads one feature of a customer's feature list.
func planFeature(doc map[string]any, key string) (allowed, listed bool) {
	for _, f := range issueObjects(field(doc, "features")) {
		if str(f, "key") == key {
			return field(f, "allowed") == true, true
		}
	}
	return false, false
}
