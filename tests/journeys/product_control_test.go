package journeys

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// productControlPrice is the journey plan's price per verified success:
// €0.25, the catalog `product init` writes.
const productControlPrice = 25000

// The usage phase's terms (ADR-20261216100339): each exported row costs
// productUsagePrice beyond the one included row, up to 100 rows a month.
const (
	productUsagePrice    = 100
	productUsageIncluded = 1
	productUsageMonthly  = 100
)

// TestProductControl is the Product Control customer journey (ADR-1701 and
// later): an owner turns an Operation into a priced product feature, assigns
// a customer to a plan, and that customer confirms the quote and starts the
// feature as a platform tenant; both sides then see the same priced usage,
// and the owner reviews the open month, which cannot be finalized yet. The
// usage phase then prices the rows each export reports (ADR-20261216100339):
// a start declares its most rows, one beyond the month's ceiling is refused,
// and the review bills the rows the run reported beyond the included one.
// The owner's webhook on the product app names Product Control events
// (ADR-20261217075549) and receives the customer's creation and the run's
// finish with its charge.
// Charges land in the open month, which cannot be finalized, so the
// month-close phase finalizes the closed month before the customer existed
// (product_control_month_close_test.go). Credit notes on a charge, handoff
// and provider export need a charged month to end and stay outside it.
//
// Product Control is internal: the product_control platform flag must be on
// for the journey account, and Operations admission open (see
// TestCustomerOperations). The journey skips when the owner API answers 404,
// unless GREGALE_JOURNEY_REQUIRE_PRODUCT_CONTROL=1 makes that a failure. The
// usage phase needs the product_control_plan_pricing_enabled and
// product_control_usage_pricing_enabled settings; it skips while either is
// off, unless GREGALE_JOURNEY_REQUIRE_PRODUCT_USAGE=1.
func TestProductControl(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	r := &productControlRun{
		ops: &customerOperationRun{tg: tg, kind: customerOperationKind{name: "product", template: "customer-operation-export"}},
	}
	r.ops.slug = tg.app(t, "product")
	// Steps are subtests; their TempDirs go when they end, so files later
	// steps read live in the journey's own directory.
	r.dir = t.TempDir()
	s := newStory(t)

	s.step("reserve_app", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "deploy", "--name", r.ops.slug, "--create-only", "--app", "--no-require-authn")
		tg.ok(t, 5*time.Minute, "env", "set", "--app", r.ops.slug, "GREGALE_API_URL="+tg.api, "GREGALE_EXPORT_SCOPE=default", "HOST=0.0.0.0")
	})
	s.step("publish_catalog", r.publishCatalog)
	s.step("owner_webhook", r.ownerWebhook)
	s.step("deploy_operation", r.deployOperation)
	s.step("assign_customer", r.assignCustomer)
	s.step("quote_and_start", r.quoteAndStart)
	s.check("customer_usage", r.customerUsage)
	s.check("owner_usage_and_review", r.ownerReview)
	s.check("explain_run", r.explainRun)
	s.check("idempotent_retry", r.idempotentRetry)
	s.check("owner_lists_customer_keys", r.ownerListsCustomerKeys)
	s.check("owner_webhook_events", r.ownerWebhookEvents)
	s.step("publish_usage_catalog", r.publishUsageCatalog)
	s.step("usage_quote_and_start", r.usageQuoteAndStart)
	s.check("usage_billed", r.usageBilled)
	s.check("finalize_closed_month", r.finalizeClosedMonth)
	s.check("statement_listed", r.statementListed)
	s.check("credit_needs_charge", r.creditNeedsCharge)
	s.check("statement_webhook", r.statementWebhook)
}

type productControlRun struct {
	ops                       *customerOperationRun
	dir, tenantID, revision   string
	operationID, quote, input string
	webhookID                 string
	// usage is set once the usage catalog is published; its steps skip
	// otherwise.
	usage      bool
	usageRunID string
	// closedMonth is the UTC month before the customer was assigned, the
	// month the journey finalizes; statementID is its statement.
	closedMonth, statementID string
}

// productKey is the idempotency key of the journey's one start.
func (r *productControlRun) productKey() string { return "journey-" + r.ops.tg.runID + "-product" }

// publishCatalog writes the starter catalog bound to the starter's Operation,
// validates and publishes it. A 404 means Product Control is not released to
// the journey account.
func (r *productControlRun) publishCatalog(t *testing.T) {
	tg := r.ops.tg
	file := filepath.Join(r.dir, "product.json")
	tg.ok(t, time.Minute, "product", "init", "--operation", "customer-export", "--env", "default", "--file", file)
	tg.ok(t, time.Minute, "product", "validate", "--file", file)
	res := tg.run(t, time.Minute, "product", "apply", "--app", r.ops.slug, "--file", file, "--json")
	if res.exit != 0 && strings.Contains(res.problem(), "not_found") && os.Getenv("GREGALE_JOURNEY_REQUIRE_PRODUCT_CONTROL") != "1" {
		t.Skipf("Product Control is not released to this account (turn on the product_control platform flag): %s", tg.redact(res.problem()))
	}
	if res.exit != 0 {
		t.Fatalf("product apply failed (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
	if r.revision = str(object(t, res.stdout), "revision"); r.revision == "" {
		t.Fatalf("product apply printed no revision: %s", tail(string(res.stdout), 500))
	}
	inspect := object(t, tg.ok(t, time.Minute, "product", "inspect", "--app", r.ops.slug, "--json").stdout)
	if str(inspect, "revision") != r.revision {
		t.Fatalf("inspect revision = %q; want the published %q", str(inspect, "revision"), r.revision)
	}
}

// deployOperation deploys the Operations HTTP starter: Product Control
// follows the named Operation onto the fully serving deployment.
func (r *productControlRun) deployOperation(t *testing.T) {
	tg := r.ops.tg
	dir := filepath.Join(t.TempDir(), "src")
	tg.ok(t, 2*time.Minute, "init", "--template", r.ops.kind.template, "--path", dir)
	tg.deployWith(t, r.ops.slug, false, "--path", dir, "--platform-tenant-required")
}

// assignCustomer creates the platform tenant, assigns it the starter plan at
// the published revision and mints its customer token.
func (r *productControlRun) assignCustomer(t *testing.T) {
	tg := r.ops.tg
	r.ops.mintTenantToken(t)
	r.tenantID = r.ops.tenantID
	r.closedMonth = closedPeriod(time.Now())
	tg.ok(t, time.Minute, "product", "customers", "assign", "--app", r.ops.slug, "--tenant", r.tenantID, "--plan", "starter", "--revision", r.revision)
	customers := tg.ok(t, time.Minute, "product", "customers", "list", "--app", r.ops.slug, "--json")
	if !strings.Contains(string(customers.stdout), r.tenantID) {
		t.Fatalf("assigned customer is not listed: %s", tail(string(customers.stdout), 800))
	}
}

// quoteAndStart confirms the quote as the customer and starts one export,
// then waits for its Operation to succeed.
func (r *productControlRun) quoteAndStart(t *testing.T) {
	quote := object(t, r.asCustomer(t, "product", "quote", "--app", r.ops.slug, "--feature", "export", "--json").stdout)
	if r.quote = str(quote, "quote"); r.quote == "" {
		t.Fatalf("quote printed no quote hash: %s", compact(quote))
	}
	if price := num(quote, "next_start_price_millicents"); int64(price) != productControlPrice {
		t.Fatalf("quoted price = %v; want %d millicents", field(quote, "next_start_price_millicents"), productControlPrice)
	}
	writeFile(t, r.dir, "input.json", `{"count":3}`)
	r.input = filepath.Join(r.dir, "input.json")
	started := object(t, r.asCustomer(t, "product", "start", "--app", r.ops.slug, "--feature", "export",
		"--input", r.input, "--key", r.productKey(), "--quote", r.quote, "--json").stdout)
	if r.operationID = str(started, "id"); r.operationID == "" {
		t.Fatalf("start printed no Operation id: %s", compact(started))
	}
	start := time.Now()
	r.ops.waitFor(t, r.operationID, "succeeded", 6*time.Minute, func(op map[string]any) bool {
		failIfSettledOtherwise(t, op, "succeeded")
		return str(op, "state") == "succeeded"
	})
	t.Logf("metric product_control_start_to_success_s=%.1f", time.Since(start).Seconds())
}

// customerUsage checks the customer's own view: one start, one verified
// success, priced once.
func (r *productControlRun) customerUsage(t *testing.T) {
	r.waitUsage(t, "customer", func() []byte {
		return r.asCustomer(t, "product", "usage", "--app", r.ops.slug, "--self", "--json").stdout
	})
}

// ownerReview checks the owner sees the same usage and a review of the open
// month that charges it, and that the open month refuses finalization.
func (r *productControlRun) ownerReview(t *testing.T) {
	tg := r.ops.tg
	r.waitUsage(t, "owner", func() []byte {
		return tg.ok(t, time.Minute, "product", "usage", "--app", r.ops.slug, "--tenant", r.tenantID, "--json").stdout
	})
	review := object(t, tg.ok(t, time.Minute, "product", "statements", "review", "--app", r.ops.slug, "--tenant", r.tenantID, "--json").stdout)
	if amount := num(review, "amount_millicents"); int64(amount) != productControlPrice {
		t.Fatalf("review amount = %v; want %d: %s", field(review, "amount_millicents"), productControlPrice, compact(review))
	}
	hash := str(review, "review_hash")
	if hash == "" {
		t.Fatalf("review printed no review_hash: %s", compact(review))
	}
	res := tg.run(t, time.Minute, "product", "statements", "finalize", "--app", r.ops.slug, "--tenant", r.tenantID, "--review-hash", hash)
	if res.exit == 0 || !strings.Contains(res.problem(), "product_billing_period_open") {
		t.Fatalf("the open month was finalized (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
}

// explainRun checks the owner's explanation of the run names its price.
func (r *productControlRun) explainRun(t *testing.T) {
	tg := r.ops.tg
	out := tg.ok(t, time.Minute, "product", "explain", r.operationID, "--app", r.ops.slug, "--json").stdout
	if !strings.Contains(string(out), strconv.Itoa(productControlPrice)) {
		t.Fatalf("explain does not show the run's price %d: %s", productControlPrice, tail(string(out), 1500))
	}
}

// ownerListsCustomerKeys reads the customer's API keys (ADR-20261216185411)
// as the owner. The journey customer signs in with a platform-tenant token,
// not Application Auth, so it has no keys: the list is empty, and that the
// owner can read it is what is checked.
func (r *productControlRun) ownerListsCustomerKeys(t *testing.T) {
	out := object(t, r.ops.tg.ok(t, time.Minute, "product", "customers", "keys", "--app", r.ops.slug, "--tenant", r.tenantID, "--json").stdout)
	keys, ok := out["keys"].([]any)
	if !ok || len(keys) != 0 {
		t.Fatalf("customer keys: want an empty list, got %v", out)
	}
}

// idempotentRetry repeats the start with the same key and input: the same
// Operation comes back and nothing is charged twice.
func (r *productControlRun) idempotentRetry(t *testing.T) {
	again := object(t, r.asCustomer(t, "product", "start", "--app", r.ops.slug, "--feature", "export",
		"--input", r.input, "--key", r.productKey(), "--quote", r.quote, "--json").stdout)
	if str(again, "id") != r.operationID {
		t.Fatalf("retry returned %q; want the original Operation %s", str(again, "id"), r.operationID)
	}
	r.waitUsage(t, "customer after retry", func() []byte {
		return r.asCustomer(t, "product", "usage", "--app", r.ops.slug, "--self", "--json").stdout
	})
}

// waitUsage waits until a usage view shows exactly one start and one
// success for export, charged once.
func (r *productControlRun) waitUsage(t *testing.T, who string, read func() []byte) {
	t.Helper()
	eventually(t, who+" usage shows the priced run", 2*time.Minute, 5*time.Second, func() (bool, string) {
		var usage struct {
			Lines []struct {
				Feature          string `json:"feature"`
				Starts           int64  `json:"starts"`
				Succeeded        int64  `json:"succeeded"`
				AmountMillicents int64  `json:"amount_millicents"`
			} `json:"lines"`
		}
		body := read()
		if err := json.Unmarshal(body, &usage); err != nil {
			return false, err.Error()
		}
		var starts, succeeded, amount int64
		for _, line := range usage.Lines {
			if line.Feature == "export" {
				starts, succeeded, amount = starts+line.Starts, succeeded+line.Succeeded, amount+line.AmountMillicents
			}
		}
		if starts > 1 || amount > productControlPrice {
			t.Fatalf("%s usage counts the run more than once: %s", who, tail(string(body), 800))
		}
		return starts == 1 && succeeded == 1 && amount == productControlPrice, tail(string(body), 400)
	})
}

// asCustomer runs the CLI as the platform tenant.
func (r *productControlRun) asCustomer(t *testing.T, args ...string) cliResult {
	t.Helper()
	tg := r.ops.tg
	res := tg.exec(t, r.ops.tenantToken, t.TempDir(), time.Minute, args...)
	if res.exit != 0 {
		t.Fatalf("%s as the customer failed (exit %d): %s", strings.Join(args[:2], " "), res.exit, tg.redact(res.problem()))
	}
	return res
}

// publishUsageCatalog prices the export's reported rows: it republishes the
// catalog with the feature's usage meter and the starter plan's unit terms,
// and moves the customer to that revision. The release gates refuse it while
// either is off.
func (r *productControlRun) publishUsageCatalog(t *testing.T) {
	tg := r.ops.tg
	raw, err := os.ReadFile(filepath.Join(r.dir, "product.json"))
	if err != nil {
		t.Fatal(err)
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	feature, _ := field(spec, "features.export").(map[string]any)
	grant, _ := field(spec, "plans.starter.features.export").(map[string]any)
	if feature == nil || grant == nil {
		t.Fatalf("product init catalog has no starter export grant: %s", compact(spec))
	}
	feature["usage"] = map[string]any{"unit": "row", "result_field": "rows"}
	grant["usage_price_millicents"], grant["included_units"], grant["monthly_units"] = productUsagePrice, productUsageIncluded, productUsageMonthly
	encoded, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.dir, "product-usage.json", string(encoded))
	file := filepath.Join(r.dir, "product-usage.json")
	tg.ok(t, time.Minute, "product", "validate", "--file", file)
	res := tg.run(t, time.Minute, "product", "apply", "--app", r.ops.slug, "--file", file, "--json")
	gated := strings.Contains(res.problem(), "product_usage_pricing_unavailable") || strings.Contains(res.problem(), "product_plan_pricing_unavailable")
	if res.exit != 0 && gated && os.Getenv("GREGALE_JOURNEY_REQUIRE_PRODUCT_USAGE") != "1" {
		t.Skipf("usage pricing is not released (turn on product_control_plan_pricing_enabled and product_control_usage_pricing_enabled): %s", tg.redact(res.problem()))
	}
	if res.exit != 0 {
		t.Fatalf("usage catalog apply failed (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
	revision := str(object(t, res.stdout), "revision")
	if revision == "" || revision == r.revision {
		t.Fatalf("usage catalog apply printed revision %q; want a new one", revision)
	}
	tg.ok(t, time.Minute, "product", "customers", "assign", "--app", r.ops.slug, "--tenant", r.tenantID, "--plan", "starter", "--revision", revision)
	r.usage = true
}

// usageQuoteAndStart quotes the most a 10-row start can cost, has a start
// beyond the month's rows refused, then exports 3 rows.
func (r *productControlRun) usageQuoteAndStart(t *testing.T) {
	if !r.usage {
		t.Skip("usage pricing is not released")
	}
	quote := object(t, r.asCustomer(t, "product", "quote", "--app", r.ops.slug, "--feature", "export", "--max-units", "10", "--json").stdout)
	hash := str(quote, "quote")
	want := productControlPrice + productUsagePrice*(10-productUsageIncluded)
	if charge := num(quote, "max_charge_millicents"); hash == "" || int64(charge) != int64(want) || str(quote, "unit") != "row" {
		t.Fatalf("usage quote = %s; want unit row and max_charge_millicents %d", compact(quote), want)
	}
	tg := r.ops.tg
	over := tg.exec(t, r.ops.tenantToken, t.TempDir(), time.Minute, "product", "start", "--app", r.ops.slug, "--feature", "export",
		"--input", r.input, "--key", r.productKey()+"-over", "--quote", hash, "--max-units", strconv.Itoa(productUsageMonthly+1), "--json")
	if over.exit == 0 || !strings.Contains(over.problem(), "product_usage_limit") {
		t.Fatalf("a start beyond monthly_units was not refused with product_usage_limit (exit %d): %s", over.exit, tg.redact(over.problem()))
	}
	started := object(t, r.asCustomer(t, "product", "start", "--app", r.ops.slug, "--feature", "export",
		"--input", r.input, "--key", r.productKey()+"-usage", "--quote", hash, "--max-units", "10", "--json").stdout)
	if r.usageRunID = str(started, "id"); r.usageRunID == "" {
		t.Fatalf("usage start printed no Operation id: %s", compact(started))
	}
	r.ops.waitFor(t, r.usageRunID, "succeeded", 6*time.Minute, func(op map[string]any) bool {
		failIfSettledOtherwise(t, op, "succeeded")
		return str(op, "state") == "succeeded"
	})
}

// usageBilled checks the owner's review bills the usage run's 3 reported
// rows: one included, two at the usage price, on top of both runs' prices.
func (r *productControlRun) usageBilled(t *testing.T) {
	if !r.usage {
		t.Skip("usage pricing is not released")
	}
	tg := r.ops.tg
	usageAmount := int64(productUsagePrice * (3 - productUsageIncluded))
	eventually(t, "the review bills the reported rows", 2*time.Minute, 5*time.Second, func() (bool, string) {
		body := tg.ok(t, time.Minute, "product", "statements", "review", "--app", r.ops.slug, "--tenant", r.tenantID, "--json").stdout
		var review struct {
			AmountMillicents int64 `json:"amount_millicents"`
			Lines            []struct {
				Unit                  string `json:"unit"`
				Units                 int64  `json:"units"`
				IncludedUnits         int64  `json:"included_units"`
				UsageAmountMillicents int64  `json:"usage_amount_millicents"`
			} `json:"lines"`
		}
		if err := json.Unmarshal(body, &review); err != nil {
			return false, err.Error()
		}
		for _, line := range review.Lines {
			if line.Unit == "row" && line.Units == 3 && line.IncludedUnits == productUsageIncluded && line.UsageAmountMillicents == usageAmount {
				return review.AmountMillicents == 2*productControlPrice+usageAmount, tail(string(body), 600)
			}
		}
		return false, tail(string(body), 600)
	})
}
