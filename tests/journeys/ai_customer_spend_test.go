package journeys

import (
	"fmt"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// The journey's customers are stable, like Customer 360's, so repeated runs
// reuse two platform tenants instead of filling the account's tenant limit.
const (
	aiCustomerRefA = "e2e-ai-customer-a"
	aiCustomerRefB = "e2e-ai-customer-b"
	// aiCustomerMarkup is customer A's rate card markup: 20%.
	aiCustomerMarkup = 2000
)

// aiCustomerSpendJourney is the state TestAICustomerSpend's steps share.
type aiCustomerSpendJourney struct {
	gw         *aiGatewayJourney
	tenantA    string
	tenantB    string
	cardStart  time.Time // when customer A's markup card is in force
	usageDate  string
	answeredA  int64 // calls for A the provider answered in this run
	lastCallAt time.Time
}

// TestAICustomerSpend is the AI spend per customer journey
// (ADR-20261212122309): a reseller names the customer each AI gateway call
// serves, sees spend per customer, gives one customer its own daily limit,
// sees the AI part of Customer 360 and bills a customer its AI use at cost
// plus a markup.
//
// Steps: add two customers (platform tenants), deploy a probe app with
// `gregale add ai` pointed at the run's shared probe as the provider, price
// its model, give customer A a USD rate card with a 20% AI markup, call the
// gateway twice for A and once for B with X-Gregale-AI-Customer, `ai
// customers` splits the day's spend between them at the price list, a
// 40-token limit of B's own refuses B's next call 429
// outbound_ai_customer_limit while A's still goes through, Customer 360
// counts A's AI calls and cost, and a statement draft for A bills its AI
// tokens at cost plus 20%. It needs no real provider key.
func TestAICustomerSpend(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiCustomerSpendJourney{gw: &aiGatewayJourney{tg: tg}}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.gw.caller = tg.app(t, "ai-customers")
	t.Cleanup(func() { j.cleanup(t) })
	s := newStory(t)
	s.step("ai_gateway_enabled", func(t *testing.T) { featureEnabled(t, tg, "ai-gateway") })
	s.step("customers_added", j.addCustomers)
	s.step("deploy_caller", j.gw.deployCaller)
	s.step("add_ai", j.gw.addAI)
	s.step("price", j.price)
	s.step("redeploy_caller", j.gw.redeployCaller)
	s.step("markup_card", j.markupCard)
	s.step("calls_name_customers", j.callForCustomers)
	s.check("usage_by_customer", j.usageByCustomer)
	s.check("customer_own_limit", j.customerOwnLimit)
	s.check("customer_360_ai", j.customer360AI)
	s.check("statement_bills_ai_markup", j.statementBillsAI)
	s.step("remove_integration", j.gw.removeIntegration)
}

func (j *aiCustomerSpendJourney) cleanup(t *testing.T) {
	if j.gw.integration != "" && j.tenantB != "" {
		j.gw.tg.run(t, time.Minute, "ai", "customer-limits", j.gw.integration, "--remove", "ref:"+aiCustomerRefB)
	}
	j.gw.cleanup(t)
}

func (j *aiCustomerSpendJourney) addCustomers(t *testing.T) {
	add := func(ref, name string) string {
		doc := object(t, j.gw.tg.ok(t, time.Minute, "api", "tenant", "add", "--external-ref", ref, "--name", name).stdout)
		id := str(doc, "id")
		if id == "" {
			t.Fatalf("tenant add printed no id: %s", compact(doc))
		}
		if str(doc, "status") == "suspended" {
			// An earlier run stopped with the customer suspended.
			j.gw.tg.ok(t, time.Minute, "api", "tenant", "resume", "--id", id)
		}
		return id
	}
	j.tenantA = add(aiCustomerRefA, "E2E AI Customer A")
	j.tenantB = add(aiCustomerRefB, "E2E AI Customer B")
}

// price prices the probe's model as TestAIGateway does: USD 10 in and 20
// out per million tokens, so one call (12 in, 30 out) costs 72 millicents.
// There is no integration cap: only B's own limit refuses.
func (j *aiCustomerSpendJourney) price(t *testing.T) {
	j.gw.tg.ok(t, time.Minute, "ai", "prices", "set", j.gw.integration, "--price", "model=gpt-e2e-probe,input=10,output=20")
}

// markupCard gives A a USD request card with a 20% AI markup. It starts at
// the next UTC minute (cards are never backdated), so the step waits until
// it is in force: AI use is billed only in minutes a markup card covers.
func (j *aiCustomerSpendJourney) markupCard(t *testing.T) {
	doc := object(t, j.gw.tg.ok(t, time.Minute, "api", "tenant", "rate-card-create", "--id", j.tenantA,
		"--currency", "USD", "--price-millicents", "1", "--ai-markup-basis-points", strconv.Itoa(aiCustomerMarkup)).stdout)
	start, err := time.Parse(time.RFC3339, str(doc, "effective_from"))
	if err != nil || num(doc, "ai_markup_basis_points") != aiCustomerMarkup {
		t.Fatalf("rate-card-create should print the card's start and its %d basis point AI markup: %s", aiCustomerMarkup, compact(doc))
	}
	j.cardStart = start.UTC()
	if wait := time.Until(j.cardStart.Add(time.Second)); wait > 0 {
		time.Sleep(wait)
	}
}

// aiCallFor is one call through the probe app naming customer ref.
func (j *aiCustomerSpendJourney) aiCallFor(maxTokens int, ref string) (map[string]any, string) {
	return j.gw.tryAICallPath("/ai?max_tokens=" + strconv.Itoa(maxTokens) + "&customer=" + url.QueryEscape("ref:"+ref))
}

func (j *aiCustomerSpendJourney) callForCustomers(t *testing.T) {
	// The first call waits out the caller's wake and rollout.
	eventually(t, "a call naming customer A reaches the provider", 2*time.Minute, 5*time.Second, func() (bool, string) {
		doc, problem := j.aiCallFor(100, aiCustomerRefA)
		if problem != "" {
			return false, problem
		}
		return str(doc, "status") == "200", compact(doc)
	})
	j.usageDate = time.Now().UTC().Format(time.DateOnly)
	j.answeredA = 1
	for _, ref := range []string{aiCustomerRefA, aiCustomerRefB} {
		doc, problem := j.aiCallFor(100, ref)
		if problem != "" || str(doc, "status") != "200" {
			t.Fatalf("a call naming customer %s: %s %s", ref, problem, compact(doc))
		}
		if ref == aiCustomerRefA {
			j.answeredA++
		}
	}
	j.lastCallAt = time.Now().UTC()
}

// customerUsage is one customer's row in `ai customers`, or nil.
func (j *aiCustomerSpendJourney) customerUsage(t *testing.T, tenant string, extra ...string) (map[string]any, map[string]any) {
	t.Helper()
	args := append([]string{"ai", "customers", j.gw.integration, "--date", j.usageDate}, extra...)
	doc := object(t, j.gw.tg.ok(t, time.Minute, args...).stdout)
	for _, item := range issueObjects(field(doc, "items")) {
		if str(item, "platform_tenant_id") == tenant {
			return doc, item
		}
	}
	return doc, nil
}

// answeredCalls is a customer's answered calls in `ai customers`, -1 when
// it is not listed. The gateway settles a call after answering it, so a
// read right after a call can miss it.
func (j *aiCustomerSpendJourney) answeredCalls(t *testing.T, tenant string) (int64, map[string]any) {
	t.Helper()
	doc, item := j.customerUsage(t, tenant)
	if item == nil {
		return -1, doc
	}
	return intField(t, item, "requests") - intField(t, item, "error_requests"), item
}

func (j *aiCustomerSpendJourney) usageByCustomer(t *testing.T) {
	// Earlier runs today used other integrations, so this one's rows are
	// this run's. Calls answered with an error cost nothing.
	for _, c := range []struct {
		tenant, ref string
		least       int64
	}{{j.tenantA, aiCustomerRefA, j.answeredA}, {j.tenantB, aiCustomerRefB, 1}} {
		var item map[string]any
		eventually(t, "ai customers counts customer "+c.ref+"'s calls", time.Minute, 3*time.Second, func() (bool, string) {
			var answered int64
			answered, item = j.answeredCalls(t, c.tenant)
			return answered >= c.least, compact(item)
		})
		answered := intField(t, item, "requests") - intField(t, item, "error_requests")
		if intField(t, item, "cost_millicents") != answered*72 || str(item, "external_ref") != c.ref {
			t.Errorf("customer %s should be billed 72 millicents per answered call: %s", c.ref, compact(item))
		}
	}
	doc, b := j.customerUsage(t, j.tenantB, "--customer", "ref:"+aiCustomerRefA)
	if b != nil || len(issueObjects(field(doc, "items"))) != 1 {
		t.Errorf("--customer ref:%s should list only that customer: %s", aiCustomerRefA, compact(doc))
	}
}

// customerOwnLimit gives B a 40-token day, less than the 42 tokens its call
// used, so B's next call is refused before the provider while A, which has
// no limit, still goes through.
func (j *aiCustomerSpendJourney) customerOwnLimit(t *testing.T) {
	// The limit is reached only by settled use: a call still settling would
	// hold it instead (outbound_ai_customer_limit_held).
	eventually(t, "B's call is settled", time.Minute, 3*time.Second, func() (bool, string) {
		answered, item := j.answeredCalls(t, j.tenantB)
		return answered >= 1, compact(item)
	})
	j.gw.tg.ok(t, time.Minute, "ai", "customer-limits", j.gw.integration, "--set", "ref:"+aiCustomerRefB+":tokens=40")
	refused, problem := j.aiCallFor(100, aiCustomerRefB)
	if problem != "" {
		t.Fatal(problem)
	}
	if str(refused, "status") != "429" || str(refused, "body.code") != "outbound_ai_customer_limit" {
		t.Fatalf("B past its own 40-token day should be refused 429 outbound_ai_customer_limit: %s", compact(refused))
	}
	if str(refused, "body.limit") != "40" || str(refused, "retry_after") == "" || str(refused, "retry_after") == "<nil>" {
		t.Errorf("the refusal should name the limit and when it resets: %s", compact(refused))
	}
	served, problem := j.aiCallFor(100, aiCustomerRefA)
	if problem != "" || str(served, "status") != "200" {
		t.Fatalf("A has no limit of its own and should still be served: %s %s", problem, compact(served))
	}
	j.answeredA++
	j.lastCallAt = time.Now().UTC()
	j.gw.tg.ok(t, time.Minute, "ai", "customer-limits", j.gw.integration, "--remove", "ref:"+aiCustomerRefB)
}

func (j *aiCustomerSpendJourney) customer360AI(t *testing.T) {
	skipHidden(t, hiddenCapabilities(t, j.gw.tg), "customer-360")
	var doc map[string]any
	// A's last call may still be settling.
	eventually(t, "Customer 360 counts A's AI calls at 72 millicents each", time.Minute, 3*time.Second, func() (bool, string) {
		doc = object(t, j.gw.tg.ok(t, time.Minute, "api", "tenant", "overview", "--external-ref", aiCustomerRefA).stdout)
		answered := intField(t, doc, "ai.requests") - intField(t, doc, "ai.error_requests")
		return answered >= j.answeredA && intField(t, doc, "ai.cost_millicents") >= j.answeredA*72, compact(field(doc, "ai"))
	})
	if intField(t, doc, "cost.ai_cost_millicents") != intField(t, doc, "ai.cost_millicents") {
		t.Errorf("the cost estimate should include the AI cost: cost %s, ai %s", compact(field(doc, "cost")), compact(field(doc, "ai")))
	}
}

// statementBillsAI drafts A's statement from the card's start to the
// minute after the last call. Revisions are additive (a later one holds
// only usage delivered after the earlier ones), so the AI tokens are summed
// over every revision of the period. Each AI line bills its tokens at cost
// plus 20%, rounded half up: a line of k calls is 42k tokens and 72k
// millicents of cost.
func (j *aiCustomerSpendJourney) statementBillsAI(t *testing.T) {
	end := j.lastCallAt.Truncate(time.Minute).Add(time.Minute)
	period := []string{"--id", j.tenantA, "--period-start", j.cardStart.Format(time.RFC3339), "--period-end", end.Format(time.RFC3339)}
	var lines []map[string]any
	eventually(t, "A's statements bill its AI calls", 2*time.Minute, 5*time.Second, func() (bool, string) {
		// A draft is refused while the period has nothing to bill yet, and
		// replays the latest revision when nothing new arrived.
		if res := j.gw.tg.run(t, time.Minute, append([]string{"api", "tenant", "statement-draft"}, period...)...); res.exit != 0 {
			return false, res.problem()
		}
		lines = j.aiStatementLines(t, period)
		var tokens int64
		for _, line := range lines {
			tokens += intField(t, line, "billable_units")
		}
		return tokens >= j.answeredA*42, fmt.Sprintf("%d AI tokens billed, want %d", tokens, j.answeredA*42)
	})
	for _, line := range lines {
		units := intField(t, line, "billable_units")
		cost := units / 42 * 72
		want := (cost*(10_000+aiCustomerMarkup) + 5_000) / 10_000
		if units%42 != 0 || intField(t, line, "amount_millicents") != want || str(line, "currency") != "USD" {
			t.Errorf("an AI line of %d tokens should bill %d millicents (cost %d plus 20%%): %s", units, want, cost, compact(line))
		}
	}
}

// aiStatementLines is this integration's AI lines across every revision of
// A's statements for the period. The list has no lines, so each revision
// is shown.
func (j *aiCustomerSpendJourney) aiStatementLines(t *testing.T, period []string) []map[string]any {
	t.Helper()
	list := object(t, j.gw.tg.ok(t, time.Minute, append([]string{"api", "tenant", "statements"}, period...)...).stdout)
	var lines []map[string]any
	for _, header := range issueObjects(field(list, "statements")) {
		doc := object(t, j.gw.tg.ok(t, time.Minute, "api", "tenant", "statement-show", "--id", j.tenantA, "--statement-id", str(header, "id")).stdout)
		for _, line := range issueObjects(field(doc, "lines")) {
			if str(line, "ai_integration_id") == j.gw.integration {
				lines = append(lines, line)
			}
		}
	}
	return lines
}
