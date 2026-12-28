package journeys

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Tenant plans TestFlagsCustomerTargeting moves its customers between. They
// cost nothing and are kept between runs, as are the customers: a tenant plan
// cannot be deleted.
const (
	targetingPlanPaid  = "e2ej-flags-paid"
	targetingPlanBasic = "e2ej-flags-basic"
)

// targetingJourney is the state TestFlagsCustomerTargeting's steps share.
type targetingJourney struct {
	*flagsJourney
	worker string // the function subscribed to cohort events
	apiKey string // for release analytics, which has no CLI
	review map[string]any
	// environment the insights API is called for; empty is production.
	environment string
}

// TestFlagsCustomerTargeting follows a product team that targets flags by
// what it knows of its customers and measures a release:
//
//   - a rule on gregale.tenant_plan follows a customer from plan to plan, and
//     a rule names a customer by external reference (ADR-20261217171317);
//   - a cohort with events on tells a subscribed function which customer
//     entered or left it, and stays silent for its baseline and once events
//     are off (ADR-20261218100941);
//   - a release review captures a saved funnel per flag value, and the
//     comparisons around a release say when they are ready
//     (ADR 20261117084505). A full before/after comparison needs 24 hours on
//     each side of a release, so it is not covered.
func TestFlagsCustomerTargeting(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipFlagsUnreleased(t, tg)
	j := &targetingJourney{flagsJourney: &flagsJourney{tg: tg, runtime: "node", count: 4, refs: "targeting", project: tg.slug("flagtgt")}}
	j.app = j.project + "-web"
	tg.ownApp(t, j.app)
	t.Cleanup(func() {
		// A project keeps its stage environments until they are deleted; this
		// one exists only when the release comparisons ran.
		tg.run(t, 2*time.Minute, "environment", "delete", j.project, "staging", "--yes")
		if res := tg.run(t, 2*time.Minute, "project", "delete", j.project, "--yes"); res.exit != 0 {
			t.Logf("warning: cleanup could not delete project %s (%s)", j.project, res.problem())
		}
	})
	s := newStory(t)
	if !s.step("deploy_project", j.deploy) {
		return
	}
	if !s.step("verified_customers", j.makeCustomers) {
		return
	}
	if !s.step("create_flag", func(t *testing.T) {
		j.flag(t, "create", "checkout", "--variants", "legacy,new", "--owner", "e2e-journeys")
	}) {
		return
	}
	s.check("tenant_plan_rule_follows_the_plan", j.planRule)
	s.check("inspector_knows_the_plan", j.inspectorKnowsPlan)
	s.check("unknown_plan_refused", j.unknownPlan)
	s.check("external_ref_rule", j.refRule)
	s.check("cohort_events_reach_a_subscriber", func(t *testing.T) { j.cohortEvents(t, s.t) })
	j.apiKey = tg.scopedKey(t, "flagtgt-api")
	s.check("release_review_per_flag_value", j.releaseReview)
	s.check("release_review_counts_the_first_minute", j.firstMinute)
	s.check("release_comparisons_name_their_ready_time", j.releaseComparisons)
	s.check("funnel_release_monitor", j.releaseMonitor)
}

// ensurePlan creates a free tenant plan unless an earlier run left it.
func (j *targetingJourney) ensurePlan(t *testing.T, name string) {
	t.Helper()
	if strings.Contains(string(j.tg.ok(t, time.Minute, "api", "tenant", "plan", "list").stdout), `"`+name+`"`) {
		return
	}
	j.tg.ok(t, time.Minute, "api", "tenant", "plan", "create", "--name", name, "--currency", "USD", "--price-millicents", "0")
}

func (j *targetingJourney) setPlan(t *testing.T, c *flagsCustomer, plan string) {
	t.Helper()
	j.tg.ok(t, time.Minute, "api", "tenant", "plan", "set", "--id", c.tenant, "--plan", plan)
}

// decides waits until the app's SDK decides for c as wanted: rule is the
// deciding rule's ID, or "" when no rule matches.
func (j *targetingJourney) decides(t *testing.T, c *flagsCustomer, rule string) {
	t.Helper()
	j.served(t, c, "/checkout", func(d map[string]any) bool {
		return str(d, "rule_id") == rule && (str(d, "variant") == "new") == (rule != "")
	})
}

// explains checks that `flag inspect` names the same deciding rule for c.
func (j *targetingJourney) explains(t *testing.T, c *flagsCustomer, rule string) {
	t.Helper()
	doc := object(t, j.flag(t, "inspect", "--key", "checkout", "--customer-id", "ref:"+c.ref, "--fallback-variant", "fallback").stdout)
	if str(doc, "rule_id") != rule || (str(doc, "value") == "new") != (rule != "") {
		t.Errorf("inspect %s = %s, want rule %q", c.ref, compact(doc), rule)
	}
}

func (j *targetingJourney) rule(t *testing.T, id string, args ...string) {
	t.Helper()
	j.flag(t, append([]string{"rule", "create", "checkout", "--id", id, "--value", "new"}, args...)...)
	t.Cleanup(func() {
		if res := j.tg.run(t, time.Minute, "flag", "rule", "delete", "checkout", "--id", id, "--project", j.project); res.exit != 0 {
			t.Errorf("delete rule %s: %s", id, res.problem())
		}
	})
}

// planRule targets the paid plan, moves two customers across it in both
// directions and checks that the plan it names cannot be renamed.
func (j *targetingJourney) planRule(t *testing.T) {
	j.ensurePlan(t, targetingPlanPaid)
	j.ensurePlan(t, targetingPlanBasic)
	up, down := j.customers[0], j.customers[1]
	j.setPlan(t, up, targetingPlanBasic)
	j.setPlan(t, down, targetingPlanPaid)
	j.rule(t, "paid", "--attr", "tenant_plan="+targetingPlanPaid)
	j.decides(t, up, "")
	j.decides(t, down, "paid")

	j.setPlan(t, up, targetingPlanPaid)
	j.setPlan(t, down, targetingPlanBasic)
	j.decides(t, up, "paid")
	j.decides(t, down, "")

	res := j.tg.run(t, time.Minute, "api", "tenant", "plan", "update", "--plan", targetingPlanPaid, "--name", targetingPlanPaid+"-x")
	if res.exit == 0 {
		j.tg.ok(t, time.Minute, "api", "tenant", "plan", "update", "--plan", targetingPlanPaid+"-x", "--name", targetingPlanPaid)
		t.Fatal("a plan that a flag rule names was renamed")
	}
	if !strings.Contains(res.problem(), "checkout") {
		t.Errorf("rename refusal = %s, want it to name the flag", res.problem())
	}
}

// inspectorKnowsPlan checks that the inspector explains a plan rule for a
// customer without being told the plan. It runs after planRule, which leaves
// the first customer on the paid plan and the second off it.
func (j *targetingJourney) inspectorKnowsPlan(t *testing.T) {
	j.rule(t, "paid", "--attr", "tenant_plan="+targetingPlanPaid)
	j.explains(t, j.customers[0], "paid")
	j.explains(t, j.customers[1], "")
}

func (j *targetingJourney) unknownPlan(t *testing.T) {
	res := j.tg.run(t, time.Minute, "flag", "rule", "create", "checkout", "--id", "nope", "--attr", "tenant_plan=e2ej-no-such-plan", "--value", "new", "--project", j.project)
	if res.exit == 0 || !strings.Contains(res.problem(), "e2ej-no-such-plan") {
		t.Errorf("a rule on an unknown plan = exit %d %s, want a refusal naming the plan", res.exit, res.problem())
	}
}

// refRule names a customer by external reference: it alone matches, and a
// reference nobody has is refused.
func (j *targetingJourney) refRule(t *testing.T) {
	named, other := j.customers[2], j.customers[3]
	j.rule(t, "named", "--customer", "ref:"+named.ref)
	j.decides(t, named, "named")
	j.decides(t, other, "")
	j.explains(t, named, "named")
	j.explains(t, other, "")
	if doc := compact(object(t, j.flag(t, "get").stdout)); !strings.Contains(doc, named.tenant) || strings.Contains(doc, "ref:"+named.ref) {
		t.Errorf("the saved rule = %s, want the tenant ID %s in place of the reference", doc, named.tenant)
	}
	res := j.tg.run(t, time.Minute, "flag", "rule", "create", "checkout", "--id", "nobody", "--customer", "ref:e2ej-no-such-customer", "--value", "new", "--project", j.project)
	if res.exit == 0 || !strings.Contains(res.problem(), "e2ej-no-such-customer") {
		t.Errorf("a rule on an unknown reference = exit %d %s, want a refusal naming it", res.exit, res.problem())
	}
}

// view has customer c view the checkout; buy also completes an order in a
// later request, so a funnel sees the two steps in order.
func (j *targetingJourney) view(t *testing.T, c *flagsCustomer, buy bool) {
	t.Helper()
	tracked := func(d map[string]any) bool { return field(d, "tracked") == true }
	j.served(t, c, "/checkout", tracked)
	if buy {
		time.Sleep(1100 * time.Millisecond)
		j.served(t, c, "/checkout?convert=1", tracked)
	}
}

// cohortEvents saves the buyers and the customers who have not bought, both
// with events on. One purchase moves a customer from one to the other, which
// must reach the subscriber as cohort.entered and cohort.left. A second
// purchase, with the buyers' events off, must only report the other cohort.
func (j *targetingJourney) cohortEvents(t, top *testing.T) {
	tg := j.tg
	requireCapabilities(t, tg, "events", "event-subscriptions")
	j.worker = tg.app(top, "cohortev")
	tg.deployWith(t, j.worker, false, "--path", fixtureSource(t, "cohort-event-worker"))
	for _, c := range j.customers {
		j.view(t, c, false)
	}
	eventually(t, "every customer's view is counted", 5*time.Minute, 15*time.Second, func() (bool, string) {
		doc, problem := j.insight(t, "retention", "get", "checkout_viewed", "order_completed", "--from", "1d")
		if doc == nil {
			return false, problem
		}
		return int(num(field(doc, "overall"), "units")) == len(j.customers), compact(doc)
	})
	ids := map[string]string{}
	for key, kind := range map[string]string{"buyers": "did", "browsers": "did_not"} {
		if _, problem := j.insight(t, "cohort", "create", key, "--kind", kind, "--event", "order_completed", "--days", "1", "--events"); problem != "" {
			t.Fatalf("create cohort %s: %s", key, problem)
		}
		top.Cleanup(func() { tg.run(top, time.Minute, "insight", "cohort", "delete", key, "--project", j.project) })
	}
	members := func(buyers, browsers int) {
		t.Helper()
		for key, want := range map[string]int{"buyers": buyers, "browsers": browsers} {
			eventually(t, fmt.Sprintf("cohort %s has %d members", key, want), 10*time.Minute, 20*time.Second, func() (bool, string) {
				doc, problem := j.insight(t, "cohort", "get", key)
				if doc == nil {
					return false, problem
				}
				if str(doc, "refreshed_at") != "" && int(num(doc, "members")) == want {
					return true, ""
				}
				tg.run(t, time.Minute, "insight", "cohort", "refresh", key, "--project", j.project)
				return false, compact(doc)
			})
		}
	}
	n := len(j.customers)
	members(0, n)
	first, second := j.customers[0], j.customers[1]
	j.view(t, first, true)
	members(1, n-1)
	lines := func(tenant string) string {
		res := tg.run(t, time.Minute, "logs", j.worker, "--grep", tenant, "--since", "1h")
		if res.exit != 0 {
			return res.problem()
		}
		return string(res.stdout)
	}
	// Tenants are shared between runs, so match this run's cohort by its ID,
	// which the events carry; the first event tells it.
	arrived := func(typ, key, tenant string) {
		t.Helper()
		eventually(t, typ+" "+key+" for "+tenant, 5*time.Minute, 5*time.Second, func() (bool, string) {
			out := lines(tenant)
			for _, line := range strings.Split(out, "\n") {
				_, rest, ok := strings.Cut(line, "e2e-cohort-event type="+typ+" cohort=")
				if !ok || !strings.Contains(rest, " key="+key+" tenant="+tenant) {
					continue
				}
				id, _, _ := strings.Cut(rest, " ")
				if ids[key] == "" {
					ids[key] = id
				}
				if id != "" && id == ids[key] {
					return true, ""
				}
			}
			return false, "not yet in `gregale logs`: " + tail(out, 400)
		})
	}
	arrived("cohort.entered", "buyers", first.tenant)
	arrived("cohort.left", "browsers", first.tenant)
	// The baseline is silent: no customer that stayed put has an event.
	for _, c := range j.customers[1:] {
		if out := lines(c.tenant); strings.Contains(out, "e2e-cohort-event ") {
			t.Errorf("customer %s never changed cohort but has an event: %s", c.ref, tail(out, 400))
		}
	}

	if _, problem := j.insight(t, "cohort", "update", "buyers", "--events=false"); problem != "" {
		t.Fatalf("turn events off: %s", problem)
	}
	j.view(t, second, true)
	members(2, n-2)
	arrived("cohort.left", "browsers", second.tenant)
	if out := lines(second.tenant); strings.Contains(out, "type=cohort.entered") {
		t.Errorf("a cohort with events off published: %s", tail(out, 400))
	}
}

// insightsPath is the environment's insights API.
func (j *targetingJourney) insightsPath(rest string) string {
	return "/v1/projects/" + j.project + "/environments/" + cmp.Or(j.environment, "production") + "/insights/" + rest
}

// analyticsAPI calls the insights API and decodes the answer, which must have
// the wanted status.
func (j *targetingJourney) analyticsAPI(t *testing.T, method, path string, body any, want int) map[string]any {
	t.Helper()
	res := j.tg.apiCall(method, j.insightsPath(path), body, j.apiKey)
	if res.err != nil || res.status != want {
		t.Fatalf("%s %s = %s, want %d", method, path, j.tg.redact(res.String()), want)
	}
	if len(res.body) == 0 {
		return nil
	}
	return jsonBody(t, res)
}

// releaseReview publishes a flag change, has customers use both values and
// captures a review of a saved funnel against that publication.
func (j *targetingJourney) releaseReview(t *testing.T) {
	if _, problem := j.insight(t, "saved", "create", "checkout-conv", "--kind", "funnel",
		"--step", "checkout_viewed", "--step", "order_completed", "--window", "1h", "--days", "1"); problem != "" {
		t.Fatalf("save the funnel: %s", problem)
	}
	// The new value goes to two customers, one of whom buys, as does one of
	// the customers on the old value.
	j.flag(t, "rule", "create", "checkout", "--id", "reviewed", "--value", "new", "--customer", j.customers[0].tenant, "--customer", j.customers[2].tenant)
	version := int(num(object(t, j.flag(t, "get").stdout), "version"))
	if version < 2 {
		t.Fatalf("flag get reports version %d", version)
	}
	for i, c := range j.customers {
		// Without an event: a customer's first counted view must carry the
		// new publication's value, not the fallback of an instance that is
		// still loading it.
		j.served(t, c, "/checkout?peek=1", func(d map[string]any) bool { return int(num(d, "config_version")) >= version })
		j.view(t, c, i < 2)
	}
	request := map[string]any{"flag": "checkout", "config_version": version, "report_key": "checkout-conv", "kind": "funnel"}
	// Request telemetry carries the start of its minute, so requests in a
	// later minute than the publication are the ones every review counts.
	time.Sleep(time.Until(time.Now().Truncate(time.Minute).Add(61 * time.Second)))
	for _, c := range j.customers {
		j.view(t, c, false)
	}
	var review map[string]any
	eventually(t, "the review counts every customer by flag value", 8*time.Minute, 20*time.Second, func() (bool, string) {
		review = j.analyticsAPI(t, http.MethodPost, "release-reviews", request, http.StatusCreated)
		steps := items(field(review, "funnel"), "steps")
		if len(steps) != 2 || int(num(steps[0], "units")) != 4 || int(num(steps[1], "units")) != 2 {
			return false, compact(review)
		}
		for _, b := range items(field(review, "funnel"), "breakdowns") {
			if str(b, "value") != "new" {
				continue
			}
			arm := items(b, "steps")
			requests := items(field(review, "requests"), "variants")
			return len(arm) == 2 && int(num(arm[0], "units")) == 2 && int(num(arm[1], "units")) == 1 && len(requests) >= 2, compact(review)
		}
		return false, compact(review)
	})
	j.review = review
	id := str(review, "id")
	if got := j.analyticsAPI(t, http.MethodGet, "release-reviews/"+id, nil, http.StatusOK); compact(field(got, "funnel")) != compact(field(review, "funnel")) {
		t.Errorf("the saved review's funnel = %s, want %s", compact(field(got, "funnel")), compact(field(review, "funnel")))
	}
	if list := compact(j.analyticsAPI(t, http.MethodGet, "release-reviews", nil, http.StatusOK)); !strings.Contains(list, id) {
		t.Errorf("review %s is not listed: %s", id, tail(list, 600))
	}
	request["config_version"] = version - 1
	j.analyticsAPI(t, http.MethodPost, "release-reviews", request, http.StatusConflict)
}

// firstMinute checks that a review counts the requests sent right after the
// publication: two per customer and one more per buyer, then one per customer
// in the next minute. Request telemetry arrives after its minute ends, so the
// review releaseReview captured can still miss the last ones.
func (j *targetingJourney) firstMinute(t *testing.T) {
	if j.review == nil {
		t.Skip("no release review was captured")
	}
	request := map[string]any{
		"flag": "checkout", "config_version": int(num(j.review, "config_version")),
		"report_key": "checkout-conv", "kind": "funnel",
	}
	sent := 3*len(j.customers) + 2
	eventually(t, fmt.Sprintf("a review counts the %d requests sent since the publication", sent), 4*time.Minute, 20*time.Second, func() (bool, string) {
		requests := field(j.analyticsAPI(t, http.MethodPost, "release-reviews", request, http.StatusCreated), "requests")
		got := 0
		for _, v := range items(requests, "variants") {
			got += int(num(v, "requests"))
		}
		return got >= sent, compact(requests)
	})
}

// publishRelease deploys the project to a staging environment, publishes that
// deployment as its release set and returns the activation that records.
// Production cannot be used: an ordinary deploy gives it a deployment in the
// default scope, which its release sets refuse (409, prod 2026-12-22).
func (j *targetingJourney) publishRelease(t *testing.T) map[string]any {
	t.Helper()
	j.environment = "staging"
	j.tg.ok(t, time.Minute, "environment", "create", j.project, j.environment)
	j.deployTo(t, "--env", j.environment)
	deployment := str(object(t, j.tg.ok(t, time.Minute, "deployment", "latest", "--app", j.app).stdout), "id")
	if deployment == "" {
		t.Fatalf("no deployment of %s", j.app)
	}
	// A release's members stay reachable for at least the release's TTL.
	j.tg.ok(t, time.Minute, "app", "update", j.app, "--revision-pin-ttl", "1h")
	base := "/v1/projects/" + j.project + "/environments/" + j.environment + "/release-sets"
	res := j.tg.apiCall(http.MethodPost, base, map[string]any{"ttl_seconds": 3600, "deployments": map[string]string{j.app: deployment}}, j.apiKey)
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("publish the release set: %s", j.tg.redact(res.String()))
	}
	res = j.tg.apiCall(http.MethodGet, base+"/activations", nil, j.apiKey)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("list activations: %s", j.tg.redact(res.String()))
	}
	activations := items(jsonBody(t, res), "items")
	if len(activations) == 0 {
		t.Fatalf("the published release has no activation: %s", res.String())
	}
	return activations[0]
}

// releaseComparisons publishes a release and asks for the comparisons around
// it. It is seconds old, so both must say when they can answer.
func (j *targetingJourney) releaseComparisons(t *testing.T) {
	defer func() { j.environment = "" }()
	activation := j.publishRelease(t)
	if _, problem := j.insight(t, "saved", "create", "checkout-conv", "--env", j.environment, "--kind", "funnel",
		"--step", "checkout_viewed", "--step", "order_completed", "--window", "1h", "--days", "1"); problem != "" {
		t.Fatalf("save the staging funnel: %s", problem)
	}
	id := str(activation, "id")
	at, err := time.Parse(time.RFC3339Nano, str(activation, "recorded_at"))
	if err != nil {
		t.Fatalf("activation time: %v", err)
	}
	refused := j.analyticsAPI(t, http.MethodPost, "events/release-comparison",
		map[string]any{"activation": id, "event": "checkout_viewed"}, http.StatusUnprocessableEntity)
	if !strings.Contains(str(refused, "detail"), "24-hour window after this release ends at") {
		t.Errorf("event comparison refusal = %s", compact(refused))
	}
	pending := j.analyticsAPI(t, http.MethodGet, "saved/checkout-conv/release-comparison/"+id, nil, http.StatusAccepted)
	ready, err := time.Parse(time.RFC3339Nano, str(pending, "ready_at"))
	if err != nil || ready.Sub(at) != 25*time.Hour {
		t.Errorf("funnel comparison ready_at = %s, want 24 h plus the 1 h window after %s", compact(pending), at)
	}
}

// releaseMonitor turns funnel release monitoring on and off.
func (j *targetingJourney) releaseMonitor(t *testing.T) {
	res := j.tg.execStdin(t, fakeSlackWebhook+"\n", time.Minute, "alert", "channel", "create",
		"--name", j.tg.slug("flagtgt"), "--kind", "slack", "--secret-stdin")
	skipUnreleased(t, res.problemCode(), res.problem())
	if res.exit != 0 {
		t.Fatalf("alert channel create: %s", res.problem())
	}
	channel := str(object(t, res.stdout), "id")
	t.Cleanup(func() { j.tg.run(t, time.Minute, "alert", "channel", "delete", channel) })
	want := map[string]any{"report_key": "checkout-conv", "channel_id": channel, "threshold": 0.2, "min_entrants": 100}
	j.analyticsAPI(t, http.MethodPut, "funnel-release-monitor", want, http.StatusOK)
	got := j.analyticsAPI(t, http.MethodGet, "funnel-release-monitor", nil, http.StatusOK)
	if str(got, "monitor.report_key") != "checkout-conv" || str(got, "monitor.channel_id") != channel {
		t.Errorf("monitor = %s, want %v", compact(got), want)
	}
	j.analyticsAPI(t, http.MethodDelete, "funnel-release-monitor", nil, http.StatusNoContent)
	if got := j.analyticsAPI(t, http.MethodGet, "funnel-release-monitor", nil, http.StatusOK); field(got, "monitor") != nil {
		t.Errorf("monitor after delete = %s", compact(got))
	}
}
