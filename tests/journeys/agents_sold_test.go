package journeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Agents sold to customers (ADR-20261222164500 slice 7) against a deployed
// Gregale: two agents, one priced per run and one by usage, each sold to one
// customer. The customers start the runs themselves, with their own tokens.
//
// A run is the codex preset with its command replaced by a short script, as
// in TestAgentRunTools, so no model runs and nothing is spent on AI.
//
// The customers and their plans are stable, like the tenant upgrade
// journey's, so repeated runs do not fill the account's lists. The agents are
// new each time: a finished run's charge stays with its customer.
const (
	soldFixedRef = "e2e-agents-sold-fixed"
	soldUsageRef = "e2e-agents-sold-usage"
	// The prices keep a run far below a cent-sized total and still make every
	// charged run more than 0.
	soldPriceUSD                = "0.01"
	soldPriceMillicents         = 1_000
	soldComputeUSD              = "5"
	soldComputeMillicents       = 500_000
	soldTimeoutSec              = 120
	soldChargeWait              = 5 * time.Minute // meterd charges once a minute
	soldPageCookie              = "__Host-gregale_agents"
	mbMillisPerGBHour     int64 = 1024 * 3_600_000
)

// soldScript is the harness: it holds memory for a few seconds, so usage is
// measurable, writes a result and exits as its input says.
const soldScript = `
import json, os, sys, time
FILES = "/input/repo/files"
event = json.load(open(sys.argv[1]))
held = bytearray(64 << 20)
time.sleep(5)
files = {}
for name in os.listdir(FILES) if os.path.isdir(FILES) else []:
    files[name] = open(os.path.join(FILES, name)).read()
with open(sys.argv[2], "w") as f:
    json.dump({"echo": event["note"], "files": files}, f)
sys.exit(event["exit"])
`

const soldSchema = `{"type":"object","required":["note","exit"],"additionalProperties":false,` +
	`"properties":{"note":{"type":"string","maxLength":200},"exit":{"type":"integer"}}}`

// soldCustomer is one customer, the plan it is on and the agent it buys.
type soldCustomer struct {
	*agentToolsJourney        // the agent
	ref, token         string // the customer
	tokenID            string
	agentID            string
	runs               []string // runs it started
}

type agentsSoldJourney struct {
	tg           *target
	fixed, usage *soldCustomer
}

// TestAgentsSoldToCustomers is a seller's first sale with each pricing model,
// from the offer to the statement. The second customer must never see the
// first one's runs.
func TestAgentsSoldToCustomers(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentsSoldJourney{tg: tg,
		fixed: &soldCustomer{agentToolsJourney: &agentToolsJourney{tg: tg, name: tg.slug("sold-fixed")}, ref: soldFixedRef},
		usage: &soldCustomer{agentToolsJourney: &agentToolsJourney{tg: tg, name: tg.slug("sold-usage")}, ref: soldUsageRef}}
	j.fixed.released(t, "agent-offers")
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "platform-tenants")
	skipHidden(t, hidden, "api-monetization")
	j.fixed.available(t)
	j.usage.key = j.fixed.key
	if res := tg.run(t, time.Minute, "api", "tenant", "plan", "list"); strings.Contains(res.problem(), "no such API route") {
		t.Skip("API monetization is not released to this account (platform flag api_monetization)")
	}
	t.Cleanup(func() { j.cleanUp(t) })
	s := newStory(t)
	for _, step := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"agents_created", j.createAgents},
		{"agents_offered", j.offer},
		{"customers_on_plans", j.addCustomers},
		{"customers_see_their_agent", j.catalogs},
		{"included_run_is_free", j.includedRun},
		{"next_run_costs_the_price", j.pricedRun},
		{"usage_run_costs_its_memory", j.usageRun},
	} {
		if !s.step(step.name, step.run) {
			return
		}
	}
	s.check("failed_run_follows_its_offer", j.failedRuns)
	s.check("customers_are_isolated", j.isolated)
	s.check("bad_inputs_are_refused", j.badInputs)
	s.check("limits_refuse_starts", j.limits)
	s.check("statement_bills_the_runs", j.statement)
	s.check("customer_disputes_a_charge", j.dispute)
	s.check("waived_run_leaves_the_bill", j.waive)
	s.check("margin_counts_memory", j.margin)
	s.check("page_opens_once", j.page)
	s.check("widget_opens_on_its_site", j.widget)
	s.check("trial_run_is_free", j.trialRun)
	s.check("schedule_starts_a_run", j.schedule)
	s.check("page_carries_the_seller", j.sellerPage)
	s.check("run_reads_a_file", j.runWithFile)
	s.check("customer_webhook_gets_its_run", j.webhook)
	s.check("conversation_answers_twice", j.conversation)
	s.check("person_takes_over_a_chat", j.takeover)
	s.check("stranger_signs_up_and_buys", j.stranger)
}

func (j *agentsSoldJourney) customers() []*soldCustomer { return []*soldCustomer{j.fixed, j.usage} }

func (c *soldCustomer) plan() string { return c.ref } // the plan is named like its customer

func (j *agentsSoldJourney) offerCLI(t *testing.T, args ...string) map[string]any {
	t.Helper()
	return object(t, j.tg.ok(t, time.Minute, append([]string{"agent", "offer"}, args...)...).stdout)
}

func (j *agentsSoldJourney) cleanUp(t *testing.T) {
	for _, c := range j.customers() {
		if c.tenant != "" {
			j.tg.run(t, time.Minute, "agent", "offer", "limits", "set", "--tenant", c.tenant, "--starts", "on", "--monthly-spend", "none")
			j.tg.run(t, time.Minute, "agent", "offer", "link", "revoke", "--tenant", c.tenant)
		}
		if c.tokenID != "" { // a customer keeps at most ten, and it outlives this run
			if r := j.tg.apiCall(http.MethodDelete, "/v1/account/platform-tenants/"+c.tenant+"/access-tokens/"+c.tokenID, nil, j.tg.token); r.status >= 300 {
				t.Errorf("revoke %s's token: %s", c.ref, r)
			}
		}
		if c.created {
			j.tg.run(t, time.Minute, "agent", "offer", "plan", "delete", c.name, "--plan", c.plan())
			j.tg.run(t, time.Minute, "agent", "offer", "delete", c.name)
		}
		c.deleteAgent(t)
	}
}

func (j *agentsSoldJourney) createAgents(t *testing.T) {
	for _, c := range j.customers() {
		r := j.tg.apiCall(http.MethodPost, "/v1/agents", map[string]any{"name": c.name,
			"harness":         map[string]any{"preset": "codex", "run": []string{"python3", "-c", soldScript, "/input/event.json", "/work/output/result.json"}},
			"prompt_template": "Echo the note in /input/event.json.", "timeout_sec": soldTimeoutSec}, c.key)
		if r.status != http.StatusCreated {
			t.Fatalf("create the agent: %s", r)
		}
		c.created = true
		if c.agentID = str(jsonBody(t, r), "id"); c.agentID == "" {
			t.Fatalf("the agent has no id: %s", r)
		}
	}
}

// offer sells both agents, then changes one term: the others must stay.
func (j *agentsSoldJourney) offer(t *testing.T) {
	schema := filepath.Join(t.TempDir(), "inputs.json")
	if err := os.WriteFile(schema, []byte(soldSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	j.offerCLI(t, "set", j.fixed.name, "--title", "E2E fixed price", "--price", soldPriceUSD)
	doc := j.offerCLI(t, "set", j.fixed.name, "--input-schema", schema, "--customer-start")
	if str(doc, "pricing.model") != "per_run" || num(doc, "pricing.price_millicents") != soldPriceMillicents || num(doc, "revision") != 2 ||
		str(doc, "title") != "E2E fixed price" || field(doc, "customer_start") != true {
		t.Fatalf("the second change lost terms of the first: %s", compact(doc))
	}
	doc = j.offerCLI(t, "set", j.usage.name, "--title", "E2E usage price", "--compute-price", soldComputeUSD, "--ai-markup-basis-points", "1000",
		"--failed-runs", "charge", "--input-schema", schema, "--customer-start")
	if str(doc, "pricing.model") != "usage" || num(doc, "pricing.compute_millicents_per_gb_hour") != soldComputeMillicents || num(doc, "max_run_millicents") <= 0 {
		t.Fatalf("usage offer: %s", compact(doc))
	}
}

func (j *agentsSoldJourney) addCustomers(t *testing.T) {
	plans := tenantUpgradePlans(t, j.tg.ok(t, time.Minute, "api", "tenant", "plan", "list").stdout)
	for _, c := range j.customers() {
		if tenantUpgradePlanID(plans, c.plan()) == "" {
			j.tg.ok(t, time.Minute, "api", "tenant", "plan", "create", "--name", c.plan(), "--currency", "USD", "--price-millicents", "1")
		}
		doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", c.ref, "--name", c.ref).stdout)
		if c.tenant = str(doc, "id"); c.tenant == "" {
			t.Fatalf("tenant add printed no id: %s", compact(doc))
		}
		j.tg.ok(t, time.Minute, "api", "tenant", "plan", "set", "--id", c.tenant, "--plan", c.plan())
		r := j.tg.apiCall(http.MethodPost, "/v1/account/platform-tenants/"+c.tenant+"/access-tokens", map[string]any{
			"name": "agents-sold-journey-" + j.tg.runID, "scopes": []string{"platform_tenant:agents:read", "platform_tenant:agents:run"},
			"expires_at": time.Now().Add(3 * time.Hour).UTC()}, j.tg.token) // an aborted run's token goes away by itself
		c.tokenID = str(jsonBody(t, r), "id")
		if c.token = str(jsonBody(t, r), "token"); r.status != http.StatusCreated || c.token == "" {
			t.Fatalf("mint a customer token: status %d", r.status)
		}
		j.tg.addSensitive(c.token)
		j.offerCLI(t, "limits", "set", "--tenant", c.tenant, "--starts", "on", "--monthly-spend", "none")
	}
	j.offerCLI(t, "plan", "set", j.fixed.name, "--plan", j.fixed.plan(), "--included-runs", "1")
	j.offerCLI(t, "plan", "set", j.usage.name, "--plan", j.usage.plan())
}

// self is a call the customer makes with its own token.
func (c *soldCustomer) self(method, path string, body any) httpResult {
	return c.tg.apiCall(method, "/v1/platform-tenant-self"+path, body, c.token)
}

// catalogs: each customer sees the agent of its own plan, at its price, and
// nothing of what the agent is or costs the seller.
func (j *agentsSoldJourney) catalogs(t *testing.T) {
	other := map[*soldCustomer]*soldCustomer{j.fixed: j.usage, j.usage: j.fixed}
	for _, c := range j.customers() {
		// A plan set for the first time applies from the next minute.
		var text string
		eventually(t, c.ref+" can start its agent", 3*time.Minute, 5*time.Second, func() (bool, string) {
			r := c.self(http.MethodGet, "/agents", nil)
			if r.status != http.StatusOK {
				t.Fatalf("list the customer's agents: %s", r)
			}
			text = string(r.body)
			for _, a := range asList(jsonBody(t, r)["items"]) {
				if str(a, "agent") == c.name && field(a, "can_start") == true {
					return true, ""
				}
			}
			return false, text
		})
		if strings.Contains(text, other[c].name) {
			t.Fatalf("%s sees the other customer's agent: %s", c.ref, text)
		}
		for _, secret := range []string{"prompt_template", "Echo the note", "codex", "markup", "compute_millicents_per_gb_hour"} {
			if strings.Contains(text, secret) {
				t.Fatalf("%s sees %q of the seller's: %s", c.ref, secret, text)
			}
		}
	}
}

// startRun starts a run as the customer. Other journeys share the account's
// concurrent runs, so a busy answer is asked again.
func (c *soldCustomer) startRun(t *testing.T, exit int) string {
	t.Helper()
	return c.startRunWith(t, map[string]any{"inputs": map[string]any{"note": c.ref, "exit": exit}})
}

func (c *soldCustomer) startRunWith(t *testing.T, body map[string]any) string {
	t.Helper()
	var id string
	eventually(t, "the customer's run accepted", agentToolsRunWait, 5*time.Second, func() (bool, string) {
		r := c.self(http.MethodPost, "/agents/"+c.name+"/runs", body)
		if r.status == http.StatusTooManyRequests && problemCode(r.body) == "agent_starts_busy" {
			return false, r.String()
		}
		if r.status != http.StatusAccepted {
			t.Fatalf("start a run: %s", r)
		}
		id = str(jsonBody(t, r), "id")
		return true, ""
	})
	c.runs = append(c.runs, id)
	return id
}

// finished waits for the customer to read the run as ended in state want and
// charged, and returns the seller's record of the charge.
func (c *soldCustomer) finished(t *testing.T, id, want string) map[string]any {
	t.Helper()
	var run map[string]any
	eventually(t, "the customer's run finished and charged", agentToolsRunWait+soldChargeWait, 5*time.Second, func() (bool, string) {
		run = jsonBody(t, c.self(http.MethodGet, "/agent-runs/"+id, nil))
		return str(run, "finished_at") != "" && field(run, "charge") != nil, compact(run)
	})
	if str(run, "state") != want {
		t.Fatalf("the run ended %s, want %s: %s", str(run, "state"), want, compact(run))
	}
	for _, charge := range c.charges(t) {
		if str(charge, "run_id") != id {
			continue
		}
		if num(charge, "amount_millicents") != num(run, "charge.amount_millicents") || str(charge, "reason") != str(run, "charge.reason") {
			t.Fatalf("seller and customer read different charges: %s, %s", compact(charge), compact(run))
		}
		return charge
	}
	t.Fatalf("the seller's charges lack run %s", id)
	return nil
}

func (c *soldCustomer) charges(t *testing.T) []map[string]any {
	t.Helper()
	doc := object(t, c.tg.ok(t, time.Minute, "agent", "offer", "charge", "list", "--tenant", c.tenant).stdout)
	return issueObjects(field(doc, "items"))
}

func wantCharge(t *testing.T, charge map[string]any, reason string, amount int64) {
	t.Helper()
	if str(charge, "reason") != reason || int64(num(charge, "amount_millicents")) != amount {
		t.Fatalf("charge = %s, want %s of %d millicents", compact(charge), reason, amount)
	}
}

func (j *agentsSoldJourney) includedRun(t *testing.T) {
	id := j.fixed.startRun(t, 0)
	wantCharge(t, j.fixed.finished(t, id, "succeeded"), "included", 0)
	r := j.fixed.self(http.MethodGet, "/agent-runs/"+id+"/outputs", nil)
	if r.status != http.StatusOK || str(jsonBody(t, r), "result.echo") != j.fixed.ref {
		t.Fatalf("the customer's result: %s", r)
	}
}

func (j *agentsSoldJourney) pricedRun(t *testing.T) {
	wantCharge(t, j.fixed.finished(t, j.fixed.startRun(t, 0), "succeeded"), "succeeded", soldPriceMillicents)
}

// usageRun: no model is called, so the charge is the measured memory at the
// seller's price, rounded half up.
func (j *agentsSoldJourney) usageRun(t *testing.T) {
	j.wantUsageCharge(t, j.usage.finished(t, j.usage.startRun(t, 0), "succeeded"), "succeeded")
}

func (j *agentsSoldJourney) wantUsageCharge(t *testing.T, charge map[string]any, reason string) {
	t.Helper()
	memory := int64(num(charge, "usage.compute_mb_ms"))
	if memory <= 0 || num(charge, "usage.ai_cost_millicents") != 0 || field(charge, "usage.capped") == true {
		t.Fatalf("usage = %s, want measured memory, no model cost and no cap", compact(charge))
	}
	want := (memory*soldComputeMillicents + mbMillisPerGBHour/2) / mbMillisPerGBHour
	if want <= 0 {
		t.Fatalf("%d MB-ms is too little to charge; the script must run longer", memory)
	}
	wantCharge(t, charge, reason, want)
}

// failedRuns: a fixed price buys a success, so a failure is free. The usage
// offer charges what a failed run used.
func (j *agentsSoldJourney) failedRuns(t *testing.T) {
	wantCharge(t, j.fixed.finished(t, j.fixed.startRun(t, 1), "failed"), "not_succeeded", 0)
	j.wantUsageCharge(t, j.usage.finished(t, j.usage.startRun(t, 1), "failed"), "unsuccessful")
}

// isolated: one customer's token reaches nothing of the other's, whichever
// route it asks.
func (j *agentsSoldJourney) isolated(t *testing.T) {
	for _, pair := range [][2]*soldCustomer{{j.fixed, j.usage}, {j.usage, j.fixed}} {
		owner, stranger := pair[0], pair[1]
		list := stranger.self(http.MethodGet, "/agent-runs", nil)
		if list.status != http.StatusOK || len(stranger.runs) == 0 || !strings.Contains(string(list.body), stranger.runs[0]) {
			t.Fatalf("%s does not see its own runs: %s", stranger.ref, list)
		}
		for _, id := range owner.runs {
			if strings.Contains(string(list.body), id) {
				t.Errorf("%s lists run %s of %s", stranger.ref, id, owner.ref)
			}
			for _, call := range [][2]string{{http.MethodGet, ""}, {http.MethodGet, "/events"}, {http.MethodGet, "/outputs"}, {http.MethodDelete, ""}} {
				if r := stranger.self(call[0], "/agent-runs/"+id+call[1], nil); r.status != http.StatusNotFound {
					t.Errorf("%s: %s %s%s of %s answered %d, want 404", stranger.ref, call[0], id, call[1], owner.ref, r.status)
				}
			}
		}
		r := stranger.self(http.MethodPost, "/agents/"+owner.name+"/runs", map[string]any{"inputs": map[string]any{"note": "x", "exit": 0}})
		if r.status != http.StatusForbidden || problemCode(r.body) != "agent_not_in_plan" {
			t.Errorf("%s started an agent its plan lacks: %s", stranger.ref, r)
		}
		// A customer's token is not the seller's.
		if r := j.tg.apiCall(http.MethodGet, "/v1/account/platform-tenants/"+owner.tenant+"/agent-charges", nil, stranger.token); r.status/100 == 2 {
			t.Errorf("%s read the seller's charges of %s", stranger.ref, owner.ref)
		}
	}
}

func (c *soldCustomer) wantRefusedStart(t *testing.T, inputs map[string]any, status int, code string) {
	t.Helper()
	r := c.self(http.MethodPost, "/agents/"+c.name+"/runs", map[string]any{"inputs": inputs})
	if r.status/100 == 2 {
		c.runs = append(c.runs, str(jsonBody(t, r), "id"))
	}
	if r.status != status || problemCode(r.body) != code {
		t.Fatalf("start with %s: %s, want %d %s", compact(inputs), r, status, code)
	}
}

func (j *agentsSoldJourney) badInputs(t *testing.T) {
	for _, inputs := range []map[string]any{{"note": "x"}, {"note": 1, "exit": 0}, {"note": "x", "exit": 0, "prompt": "do something else"}} {
		j.usage.wantRefusedStart(t, inputs, http.StatusUnprocessableEntity, "agent_inputs_invalid")
	}
}

// limits: the seller pauses one customer, then leaves it less than one run
// can cost. The other customer is not affected.
func (j *agentsSoldJourney) limits(t *testing.T) {
	good := map[string]any{"note": "x", "exit": 0}
	j.offerCLI(t, "limits", "set", "--tenant", j.fixed.tenant, "--starts", "paused")
	j.fixed.wantRefusedStart(t, good, http.StatusConflict, "agent_starts_paused")
	if doc := j.offerCLI(t, "limits", "get", "--tenant", j.usage.tenant); field(doc, "effective.starts_paused") != false {
		t.Fatalf("pausing one customer paused the other: %s", compact(doc))
	}
	j.offerCLI(t, "limits", "set", "--tenant", j.fixed.tenant, "--starts", "on", "--monthly-spend", "0.00001")
	j.fixed.wantRefusedStart(t, good, http.StatusTooManyRequests, "agent_customer_limit")
	j.offerCLI(t, "limits", "set", "--tenant", j.fixed.tenant, "--monthly-spend", "none")
}

// agentLines drafts the statement of the month the customer's runs finished
// in and returns what it bills for its agent.
func (j *agentsSoldJourney) agentLines(t *testing.T, c *soldCustomer) (runs, amount int64) {
	t.Helper()
	month := ""
	for _, charge := range c.charges(t) {
		if str(charge, "agent") == c.name {
			month = str(charge, "finished_at")[:len("2006-01")]
		}
	}
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "statement", "draft", "--id", c.tenant, "--month", month).stdout)
	for _, line := range issueObjects(field(doc, "lines")) {
		if str(line, "agent_id") == c.agentID {
			runs += int64(num(line, "billable_units"))
			amount += int64(num(line, "amount_millicents"))
		}
	}
	return runs, amount
}

// billed is what the customer's charges of its agent add up to.
func (c *soldCustomer) billed(t *testing.T) (runs, amount int64) {
	t.Helper()
	for _, charge := range c.charges(t) {
		if str(charge, "agent") == c.name && num(charge, "amount_millicents") > 0 && field(charge, "waiver") == nil {
			runs++
			amount += int64(num(charge, "amount_millicents"))
		}
	}
	return runs, amount
}

func (j *agentsSoldJourney) statement(t *testing.T) {
	for _, c := range j.customers() {
		runs, amount := j.agentLines(t, c)
		wantRuns, wantAmount := c.billed(t)
		if wantRuns == 0 || runs != wantRuns || amount != wantAmount {
			t.Fatalf("%s's statement bills %d runs for %d millicents, its charges are %d runs for %d", c.ref, runs, amount, wantRuns, wantAmount)
		}
	}
}

// dispute: the customer disputes a charge, and the seller keeps it with a
// reply. The next step waives the run, which a rejection still allows
// (ADR-20261230092924).
func (j *agentsSoldJourney) dispute(t *testing.T) {
	var run string
	for _, charge := range j.fixed.charges(t) {
		if str(charge, "agent") == j.fixed.name && num(charge, "amount_millicents") > 0 {
			run = str(charge, "run_id")
		}
	}
	if run == "" {
		t.Fatal("no charged run to dispute")
	}
	const reason, reply = "the file is empty", "it has 3 lines"
	path := "/agent-runs/" + run
	if r := j.usage.self(http.MethodPost, path+"/dispute", map[string]any{"reason": reason}); r.status != http.StatusNotFound {
		t.Fatalf("another customer disputed the run: %d %s", r.status, tail(string(r.body), 500))
	}
	if r := j.fixed.self(http.MethodPost, path+"/dispute", map[string]any{"reason": reason}); r.status != http.StatusOK {
		t.Fatalf("dispute = %d %s", r.status, tail(string(r.body), 500))
	}
	if doc := j.offerCLI(t, "dispute", "list"); !strings.Contains(compact(doc), run) {
		t.Fatalf("the seller does not see the dispute: %s", compact(doc))
	}
	doc := j.offerCLI(t, "dispute", "reject", run, "--tenant", j.fixed.tenant, "--reply", reply)
	if str(doc, "dispute.state") != "rejected" || field(doc, "waiver") != nil {
		t.Fatalf("rejected = %s", compact(doc))
	}
	if r := j.fixed.self(http.MethodGet, path, nil); r.status != http.StatusOK || !strings.Contains(string(r.body), reply) {
		t.Fatalf("the customer does not read the reply: %d %s", r.status, tail(string(r.body), 500))
	}
}

func (j *agentsSoldJourney) waive(t *testing.T) {
	for _, charge := range j.fixed.charges(t) {
		if str(charge, "agent") != j.fixed.name || num(charge, "amount_millicents") == 0 {
			continue
		}
		j.offerCLI(t, "charge", "waive", str(charge, "run_id"), "--tenant", j.fixed.tenant, "--reason", "journey")
	}
	doc := j.tg.run(t, time.Minute, "api", "tenant", "statement", "draft", "--id", j.fixed.tenant, "--month", time.Now().UTC().Format("2006-01"))
	if doc.exit == 0 && strings.Contains(string(doc.stdout), j.fixed.agentID) {
		t.Fatalf("the statement still bills the waived run: %s", tail(string(doc.stdout), 1500))
	}
	if runs, amount := j.fixed.billed(t); runs != 0 || amount != 0 {
		t.Fatalf("%d runs for %d millicents are still charged after the waiver", runs, amount)
	}
}

// margin: the seller's view of the customer prices the runs' memory.
func (j *agentsSoldJourney) margin(t *testing.T) {
	skipHidden(t, hiddenCapabilities(t, j.tg), "customer-360")
	doc := object(t, j.tg.ok(t, time.Minute, "api", "tenant", "overview", "--id", j.usage.tenant).stdout)
	if num(doc, "cost.agent_compute_cost_millicents") <= 0 || num(doc, "cost.agent_compute_cost_millicents") != num(doc, "agents.compute_cost_millicents") {
		t.Fatalf("cost = %s, agents = %s; want the runs' memory priced", compact(field(doc, "cost")), compact(field(doc, "agents")))
	}
	_, billed := j.usage.billed(t)
	for _, u := range issueObjects(field(doc, "agents.usage")) {
		if str(u, "agent_id") == j.usage.agentID {
			if num(u, "compute_mb_ms") <= 0 || int64(num(u, "revenue_millicents")) != billed {
				t.Fatalf("the agent's part = %s, want revenue %d", compact(u), billed)
			}
			return
		}
	}
	t.Fatalf("the overview lacks agent %s: %s", j.usage.name, compact(field(doc, "agents")))
}

// page: the link opens the customer's page once, for that customer only, and
// revoking ends the session.
func (j *agentsSoldJourney) page(t *testing.T) {
	doc := j.offerCLI(t, "link", "create", "--tenant", j.fixed.tenant, "--seller-name", "E2E Seller")
	link, err := url.Parse(str(doc, "url"))
	if err != nil {
		t.Fatal("the link is not a URL")
	}
	secret := strings.TrimPrefix(link.Fragment, "link=")
	if secret == "" || secret == link.Fragment || strings.Contains(link.RawQuery, secret) {
		t.Fatalf("the link carries no secret in its fragment: %s", compact(field(doc, "scopes")))
	}
	j.tg.addSensitive(secret)
	if r := get(j.tg.api + "/v1/customer-agents"); r.status != http.StatusOK || !strings.Contains(r.header.Get("Content-Security-Policy"), "trusted-types 'none'") {
		t.Fatalf("the agents page: status %d, policy %q", r.status, r.header.Get("Content-Security-Policy"))
	}
	body, _ := json.Marshal(map[string]string{"link": secret})
	open := func() httpResult {
		return send(http.MethodPost, j.tg.api+"/v1/customer-agents/session", map[string]string{"Content-Type": "application/json"}, body)
	}
	first := open()
	if first.status != http.StatusCreated || str(jsonBody(t, first), "seller_name") != "E2E Seller" {
		t.Fatalf("open the link: status %d", first.status)
	}
	cookie := ""
	for _, c := range (&http.Response{Header: first.header}).Cookies() {
		if c.Name == soldPageCookie {
			cookie = c.Name + "=" + c.Value
			j.tg.addSensitive(c.Value)
		}
	}
	if again := open(); again.status != http.StatusUnauthorized {
		t.Fatalf("the link opened twice: status %d", again.status)
	}
	runs := func() httpResult {
		return fetch(http.MethodGet, j.tg.api+"/v1/customer-agents/self/agent-runs", map[string]string{"Cookie": cookie})
	}
	r := runs()
	if r.status != http.StatusOK || !strings.Contains(string(r.body), j.fixed.runs[0]) || strings.Contains(string(r.body), j.usage.runs[0]) {
		t.Fatalf("the page's runs: %s", r)
	}
	// The link allowed reading only, and a write needs the page's token too.
	start := send(http.MethodPost, j.tg.api+"/v1/customer-agents/self/agents/"+j.fixed.name+"/runs",
		map[string]string{"Cookie": cookie, "Content-Type": "application/json"}, []byte(`{"inputs":{"note":"x","exit":0}}`))
	if start.status != http.StatusForbidden {
		t.Fatalf("a read-only page started a run: %s", start)
	}
	j.tg.ok(t, time.Minute, "agent", "offer", "link", "revoke", "--tenant", j.fixed.tenant)
	if r := runs(); r.status != http.StatusUnauthorized {
		t.Fatalf("a revoked session still reads: status %d, want 401", r.status)
	}
}

// trialRun: the offer gains one free run. The customer has bought runs
// before, but had no free one yet, so its next run is free.
func (j *agentsSoldJourney) trialRun(t *testing.T) {
	doc := j.offerCLI(t, "set", j.fixed.name, "--trial-runs", "1")
	if num(doc, "trial_runs") != 1 || num(doc, "pricing.price_millicents") != soldPriceMillicents {
		t.Fatalf("offer: %s", compact(doc))
	}
	if r := j.fixed.self(http.MethodGet, "/agents", nil); !strings.Contains(string(r.body), `"trial_runs_left":1`) {
		t.Fatalf("the customer is not told of its free run: %s", r)
	}
	wantCharge(t, j.fixed.finished(t, j.fixed.startRun(t, 0), "succeeded"), "trial", 0)
	wantCharge(t, j.fixed.finished(t, j.fixed.startRun(t, 0), "succeeded"), "succeeded", soldPriceMillicents)
}

// schedule: a run starts by itself at the time the customer planned.
func (j *agentsSoldJourney) schedule(t *testing.T) {
	c, at := j.usage, time.Now().UTC().Add(2*time.Minute)
	r := c.self(http.MethodPost, "/agents/"+c.name+"/schedules", map[string]any{"schedule": fmt.Sprintf("%d %d * * *", at.Minute(), at.Hour()),
		"inputs": map[string]any{"note": c.ref, "exit": 0}})
	id := str(jsonBody(t, r), "id")
	if r.status != http.StatusCreated || id == "" {
		t.Fatalf("schedule a run: %s", r)
	}
	t.Cleanup(func() {
		if r := c.self(http.MethodDelete, "/agent-schedules/"+id, nil); r.status != http.StatusNoContent && r.status != http.StatusNotFound {
			t.Errorf("delete the schedule: %s", r)
		}
	})
	if r := j.fixed.self(http.MethodDelete, "/agent-schedules/"+id, nil); r.status != http.StatusNotFound {
		t.Fatalf("another customer's token deleted the schedule: %s", r)
	}
	// A refusal that passes, such as a busy account, is tried again after ten
	// minutes.
	eventually(t, "the scheduled run finished", 20*time.Minute, 15*time.Second, func() (bool, string) {
		r := c.self(http.MethodGet, "/agent-runs?limit=10", nil)
		for _, run := range asList(jsonBody(t, r)["items"]) {
			if field(run, "scheduled") == true {
				return str(run, "state") == "succeeded", compact(run)
			}
		}
		return false, c.self(http.MethodGet, "/agent-schedules", nil).String()
	})
	doc := j.offerCLI(t, "schedule", "list", "--tenant", c.tenant)
	for _, s := range issueObjects(field(doc, "items")) {
		if str(s, "id") == id && str(s, "last_run_id") != "" && str(s, "state") == "active" {
			j.tg.ok(t, time.Minute, "agent", "offer", "schedule", "delete", id, "--tenant", c.tenant)
			return
		}
	}
	t.Fatalf("the seller does not see the schedule: %s", compact(doc))
}

// sellerPage: the name set for the page is what the customer reads. The
// account's own settings come back afterwards.
func (j *agentsSoldJourney) sellerPage(t *testing.T) {
	before := j.offerCLI(t, "page", "get")
	name := str(before, "seller_name")
	if name == "" {
		name = "none"
	}
	t.Cleanup(func() { j.tg.run(t, time.Minute, "agent", "offer", "page", "set", "--seller-name", name) })
	doc := j.offerCLI(t, "page", "set", "--seller-name", "E2E Page Seller")
	if str(doc, "seller_name") != "E2E Page Seller" || str(doc, "home_url") != str(before, "home_url") || str(doc, "domain") != str(before, "domain") {
		t.Fatalf("page = %s, was %s", compact(doc), compact(before))
	}
	link, err := url.Parse(str(j.offerCLI(t, "link", "create", "--tenant", j.fixed.tenant), "url"))
	if err != nil {
		t.Fatal("the link is not a URL")
	}
	secret := strings.TrimPrefix(link.Fragment, "link=")
	j.tg.addSensitive(secret)
	body, _ := json.Marshal(map[string]string{"link": secret})
	r := send(http.MethodPost, "https://"+link.Host+"/v1/customer-agents/session", map[string]string{"Content-Type": "application/json"}, body)
	if r.status != http.StatusCreated || str(jsonBody(t, r), "seller_name") != "E2E Page Seller" {
		t.Fatalf("open the page: status %d", r.status)
	}
}

// runWithFile: a file the customer uploads is in its run, and only its own
// runs can use it.
func (j *agentsSoldJourney) runWithFile(t *testing.T) {
	if doc := j.offerCLI(t, "set", j.usage.name, "--files", "optional"); str(doc, "files") != "optional" || field(doc, "customer_start") != true {
		t.Fatalf("offer: %s", compact(doc))
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "terms.txt")
	if err == nil {
		_, err = part.Write([]byte("ninety days"))
	}
	if err != nil || form.Close() != nil {
		t.Fatal("write the upload")
	}
	c := j.usage
	r := send(http.MethodPost, j.tg.api+"/v1/platform-tenant-self/agents/"+c.name+"/files",
		map[string]string{"Authorization": "Bearer " + c.token, "Content-Type": form.FormDataContentType()}, body.Bytes())
	files := str(jsonBody(t, r), "id")
	if r.status != http.StatusCreated || files == "" {
		t.Fatalf("upload a file: %s", r)
	}
	inputs := map[string]any{"note": c.ref, "exit": 0}
	if r := j.fixed.self(http.MethodPost, "/agents/"+j.fixed.name+"/runs", map[string]any{"inputs": inputs, "files_id": files}); r.status/100 != 4 {
		t.Fatalf("another customer started a run with the file: %s", r)
	}
	id := c.startRunWith(t, map[string]any{"inputs": inputs, "files_id": files})
	c.finished(t, id, "succeeded")
	out := c.self(http.MethodGet, "/agent-runs/"+id+"/outputs", nil)
	if text := compact(field(jsonBody(t, out), "result.files")); out.status != http.StatusOK || !strings.Contains(text, "ninety days") {
		t.Fatalf("the run did not read the file: %s", out)
	}
}

// webhook: the customer sets its own receiver, and the seller sees the
// delivery of its run. The receiver answers 404; the delivery is what counts.
func (j *agentsSoldJourney) webhook(t *testing.T) {
	c := j.usage
	r := c.self(http.MethodPut, "/agent-webhook", map[string]any{"url": j.tg.api + "/e2e-agents-sold", "events": []string{"platform_tenant.agent_run.finished"}})
	hook := jsonBody(t, r)
	if r.status != http.StatusOK || str(hook, "secret") == "" {
		t.Fatalf("set the webhook: status %d", r.status)
	}
	j.tg.addSensitive(str(hook, "secret"))
	t.Cleanup(func() {
		if r := c.self(http.MethodDelete, "/agent-webhook", nil); r.status != http.StatusNoContent {
			t.Errorf("delete the webhook: %s", r)
		}
	})
	if r := c.self(http.MethodGet, "/agent-webhook", nil); r.status != http.StatusOK || strings.Contains(string(r.body), str(hook, "secret")) {
		t.Fatalf("read the webhook: status %d", r.status)
	}
	if r := j.fixed.self(http.MethodGet, "/agent-webhook", nil); r.status != http.StatusNotFound {
		t.Fatalf("another customer reads the webhook: status %d", r.status)
	}
	id := c.startRun(t, 0)
	c.finished(t, id, "succeeded")
	hooks := "/v1/account/platform-tenants/" + c.tenant + "/webhooks"
	hookID := ""
	for _, h := range asList(jsonBody(t, j.tg.apiCall(http.MethodGet, hooks, nil, j.tg.token))["webhooks"]) {
		if str(h, "target_url") == str(hook, "url") {
			hookID = str(h, "id")
		}
	}
	if hookID == "" {
		t.Fatal("the seller does not see the customer's webhook")
	}
	eventually(t, "the run's event was sent", 5*time.Minute, 10*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, hooks+"/"+hookID+"/deliveries", nil, j.tg.token)
		return r.status == http.StatusOK && strings.Contains(string(r.body), "platform_tenant.agent_run.finished"), r.String()
	})
}

// takeover: while the seller has a customer's chat, its messages start no run.
// The inbox and its emails stay out: the list of people is the account's own.
func (j *agentsSoldJourney) takeover(t *testing.T) {
	c := j.usage
	if doc := j.offerCLI(t, "set", c.name, "--chat", "--chat-person"); field(doc, "chat_person") != true {
		t.Fatalf("offer: %s", compact(doc))
	}
	r := c.self(http.MethodPost, "/agents/"+c.name+"/conversations", map[string]any{"message": "hello", "inputs": map[string]any{"note": c.ref, "exit": 0}})
	if code := problemCode(r.body); code == "agent_chat_off" {
		t.Skipf("hosted conversations are not released to this account: %s", code)
	}
	id := str(jsonBody(t, r), "id")
	if r.status != http.StatusCreated || id == "" {
		t.Fatalf("start a conversation: %s", r)
	}
	path := "/agent-conversations/" + id
	t.Cleanup(func() { c.self(http.MethodDelete, path, nil) })
	j.offerCLI(t, "chat", "join", id, "--name", "E2E Ada")
	if r := c.self(http.MethodPost, path+"/messages", map[string]any{"message": "for a person"}); r.status != http.StatusAccepted {
		t.Fatalf("write to the person: %s", r)
	}
	j.offerCLI(t, "chat", "answer", id, "--message", "from a person")
	// The run of the first message ends; nothing else started one.
	eventually(t, "the turn ended", agentToolsRunWait, 5*time.Second, func() (bool, string) {
		r := c.self(http.MethodGet, path, nil)
		doc := jsonBody(t, r)
		return str(doc, "state") == "idle" && str(doc, "person.name") == "E2E Ada", r.String()
	})
	runs, answered := 0, false
	for _, m := range asList(jsonBody(t, c.self(http.MethodGet, path+"/messages", nil))["items"]) {
		if str(m, "role") == "user" && str(m, "run_id") != "" {
			runs++
		}
		answered = answered || str(m, "role") == "person" && str(m, "author") == "E2E Ada" && str(m, "content") == "from a person"
	}
	if runs != 1 || !answered {
		t.Fatalf("%d messages started a run, want 1; the customer reads the person: %v", runs, answered)
	}
	j.offerCLI(t, "chat", "leave", id)
	if doc := jsonBody(t, c.self(http.MethodGet, path, nil)); str(doc, "person.state") != "ended" {
		t.Fatalf("after the chat was handed back: %s", compact(doc))
	}
}

// conversation: each message is a run of its own, answered from the ones
// before it. The harness is a script, so its answer is not read.
func (j *agentsSoldJourney) conversation(t *testing.T) {
	c := j.usage
	if doc := j.offerCLI(t, "set", c.name, "--chat"); field(doc, "chat") != true {
		t.Fatalf("offer: %s", compact(doc))
	}
	r := c.self(http.MethodPost, "/agents/"+c.name+"/conversations", map[string]any{"message": "hello", "inputs": map[string]any{"note": c.ref, "exit": 0}})
	if code := problemCode(r.body); code == "agent_chat_off" {
		t.Skipf("hosted conversations are not released to this account: %s", code)
	}
	id := str(jsonBody(t, r), "id")
	if r.status != http.StatusCreated || id == "" {
		t.Fatalf("start a conversation: %s", r)
	}
	path := "/agent-conversations/" + id
	t.Cleanup(func() { c.self(http.MethodDelete, path, nil) })
	if r := j.fixed.self(http.MethodGet, path, nil); r.status != http.StatusNotFound {
		t.Fatalf("another customer reads the conversation: status %d", r.status)
	}
	idle := func() {
		eventually(t, "the turn ended", agentToolsRunWait, 5*time.Second, func() (bool, string) {
			r := c.self(http.MethodGet, path, nil)
			return str(jsonBody(t, r), "state") == "idle", r.String()
		})
	}
	idle()
	if r := c.self(http.MethodPost, path+"/messages", map[string]any{"message": "and again"}); r.status != http.StatusAccepted {
		t.Fatalf("send a second message: %s", r)
	}
	idle()
	asked := 0
	for _, m := range asList(jsonBody(t, c.self(http.MethodGet, path+"/messages", nil))["items"]) {
		if str(m, "role") == "user" {
			asked++
		}
	}
	if asked != 2 {
		t.Fatalf("the conversation has %d messages of the customer's, want 2", asked)
	}
}
