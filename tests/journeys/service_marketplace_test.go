package journeys

// adr: 20261224104108 — one account sells a route, and a second account
// finds, enables and calls it with its own key. The service is our own
// document summary (examples/doc-summary-service), run without a model.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	// marketService keeps one name over all runs: an account may list 50
	// services, and an unpublished one still counts.
	marketService = "journey-doc-summary"
	marketHandle  = "e2e-journeys"
	// marketPagePrice is the price of a page, in millicents.
	marketPagePrice = 200
)

func TestServiceMarketplace(t *testing.T) {
	tg := needs(t, tierFull, true)
	if tg.otherToken == "" {
		t.Skip("needs a second account as the buyer: set GREGALE_E2E_OTHER_TOKEN")
	}
	if res := tg.run(t, time.Minute, "market", "listings"); res.exit != 0 {
		t.Skipf("the marketplace is not released to the seller's account (capability service-marketplace): %s", res.problem())
	}
	j := &marketJourney{tg: tg}
	res := tg.runAs(t, tg.otherToken, time.Minute, "market", "usage")
	if res.exit != 0 {
		t.Skipf("the marketplace is not released to the buyer's account: %s", res.problem())
	}
	if num(object(t, res.stdout), "balance.available_millicents") < 100_000 {
		t.Skip("the buyer has less than $1 of test money: gregalectl accounts market-credit --cents 1000")
	}
	t.Parallel()
	j.app = tg.app(t, "summary")
	t.Cleanup(func() {
		tg.runAs(t, tg.otherToken, time.Minute, "market", "disable", j.service())
		tg.run(t, time.Minute, "market", "unpublish", marketService)
	})
	s := newStory(t)
	s.step("service_deployed", j.deployed)
	s.step("service_published", j.published)
	s.check("direct_calls_refused", j.directCallsRefused)
	s.step("buyer_finds_service", j.buyerFindsService)
	s.step("buyer_enables_service", j.buyerEnablesService)
	s.step("call_charged_by_page", j.callChargedByPage)
	s.check("failed_call_is_free", j.failedCallIsFree)
	s.check("limit_stops_calls", j.limitStopsCalls)
	s.check("seller_refunds", j.sellerRefunds)
	s.check("unpublished_takes_no_calls", j.unpublishedTakesNoCalls)
}

type marketJourney struct {
	tg          *target
	app, handle string
	call        string // the charged call
}

func (j *marketJourney) service() string { return j.handle + "/" + marketService }

func (j *marketJourney) buyer(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.runAs(t, j.tg.otherToken, 2*time.Minute, append([]string{"market"}, args...)...)
}

func (j *marketJourney) buyerOK(t *testing.T, args ...string) map[string]any {
	t.Helper()
	res := j.buyer(t, args...)
	if res.exit != 0 {
		t.Fatalf("gregale market %s: exit %d: %s", strings.Join(args, " "), res.exit, j.tg.redact(res.problem()))
	}
	return object(t, res.stdout)
}

func (j *marketJourney) balance(t *testing.T) int64 {
	t.Helper()
	return int64(num(j.buyerOK(t, "usage"), "balance.balance_millicents"))
}

func (j *marketJourney) deployed(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "examples", "doc-summary-service"))); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	raw = []byte(strings.Replace(string(raw), `"start": "node`, `"start": "SUMMARY_MODEL=none node`, 1))
	if err := os.WriteFile(manifest, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	j.tg.deploy(t, j.app, "--path", dir)
}

func (j *marketJourney) published(t *testing.T) {
	if res := j.tg.run(t, time.Minute, "market", "publisher"); res.exit == 0 {
		j.handle = str(object(t, res.stdout), "handle")
	} else {
		j.handle = str(object(t, j.tg.ok(t, time.Minute, "market", "publisher", marketHandle, "--name", "E2E journeys").stdout), "handle")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "doc-summary-service", "service.json"))
	if err != nil {
		t.Fatal(err)
	}
	var listing map[string]any
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	listing["app"] = j.app
	if raw, err = json.Marshal(listing); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "service.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	out := object(t, j.tg.ok(t, 2*time.Minute, "market", "publish", marketService, "--file", file).stdout)
	if str(out, "address") != j.service() {
		t.Fatalf("published %s", compact(out))
	}
}

func (j *marketJourney) directCallsRefused(t *testing.T) {
	eventually(t, "the app's own URL refuses the sold route", time.Minute, 3*time.Second, func() (bool, string) {
		r := send(http.MethodPost, j.tg.appURL(j.app)+"/summarize", map[string]string{"Content-Type": "application/json"}, []byte(`{"text":"Free?"}`))
		return r.status == http.StatusForbidden && strings.Contains(string(r.body), "market_only_route"), r.String()
	})
	if r := get(j.tg.appURL(j.app) + "/healthz"); r.status != http.StatusOK {
		t.Fatalf("another route of the app: %s", r)
	}
}

func (j *marketJourney) buyerFindsService(t *testing.T) {
	found := j.buyer(t, "search", "document summary")
	if found.exit != 0 || !strings.Contains(string(found.stdout), j.service()) {
		t.Fatalf("search (exit %d): %s", found.exit, tail(string(found.stdout), 1500))
	}
	shown := j.buyerOK(t, "get", j.service())
	if num(shown, "most_per_call_millicents") != 200*marketPagePrice || str(shown, "content.data_statement") == "" || str(shown, "content.path") != "" {
		t.Fatalf("service %s", compact(shown))
	}
	if res := j.buyer(t, "call", j.service(), "--data", `{"text":"Not enabled."}`); res.exit == 0 {
		t.Fatal("called a service that is not enabled")
	}
}

func (j *marketJourney) buyerEnablesService(t *testing.T) {
	out := j.buyerOK(t, "enable", j.service(), "--limit", "1", "--yes")
	if num(out, "monthly_limit_millicents") != 100_000 {
		t.Fatalf("enabled %s", compact(out))
	}
}

func (j *marketJourney) callChargedByPage(t *testing.T) {
	before := j.balance(t)
	// 4,500 characters are two started pages.
	body, _ := json.Marshal(map[string]any{"text": strings.Repeat("The term ends in May. ", 205)[:4500], "max_words": 20})
	out := j.buyerOK(t, "call", j.service(), "--data", string(body))
	if num(out, "pages") != 2 || !strings.HasPrefix(str(out, "summary"), "The term ends in May.") {
		t.Fatalf("answer %s", compact(out))
	}
	if paid := before - j.balance(t); paid != 2*marketPagePrice {
		t.Fatalf("two pages cost %d millicents", paid)
	}
	calls, _ := field(j.buyerOK(t, "calls", j.service()), "items").([]any)
	if len(calls) == 0 || num(calls[0], "units") != 2 || str(calls[0], "state") != "succeeded" {
		t.Fatalf("calls %v", calls)
	}
	j.call = str(calls[0], "id")
}

func (j *marketJourney) failedCallIsFree(t *testing.T) {
	before := j.balance(t)
	if res := j.buyer(t, "call", j.service(), "--data", `{"text":" "}`); res.exit == 0 {
		t.Fatalf("an empty document was summarized: %s", res.stdout)
	}
	if after := j.balance(t); after != before {
		t.Fatalf("a failed call cost %d millicents", before-after)
	}
}

func (j *marketJourney) limitStopsCalls(t *testing.T) {
	j.buyerOK(t, "enable", j.service(), "--limit", "0")
	if res := j.buyer(t, "call", j.service(), "--data", `{"text":"Over the limit."}`); res.exit == 0 {
		t.Fatal("called a service past its monthly limit")
	}
	j.buyerOK(t, "enable", j.service(), "--limit", "1")
}

func (j *marketJourney) sellerRefunds(t *testing.T) {
	before := j.balance(t)
	j.tg.ok(t, time.Minute, "market", "refund", j.call, "--reason", "journey")
	if back := j.balance(t) - before; back != 2*marketPagePrice {
		t.Fatalf("the refund returned %d millicents", back)
	}
	if res := j.tg.run(t, time.Minute, "market", "refund", j.call, "--reason", "again"); res.exit == 0 {
		t.Fatal("refunded one call twice")
	}
	if e := object(t, j.tg.ok(t, time.Minute, "market", "earnings").stdout); num(e, "refunds") < 1 || field(e, "test_money") != true {
		t.Fatalf("earnings %s", compact(e))
	}
	p := object(t, j.tg.ok(t, time.Minute, "market", "profit").stdout)
	services, _ := p["services"].([]any)
	for _, s := range services {
		if field(s, "name") == marketService {
			if num(s, "calls") < 1 || num(s, "refunded_millicents") < 2*marketPagePrice || field(s, "costs.ai_basis") == nil {
				t.Fatalf("profit %s", compact(s))
			}
			return
		}
	}
	t.Fatalf("no profit for the service: %s", compact(p))
}

func (j *marketJourney) unpublishedTakesNoCalls(t *testing.T) {
	j.tg.ok(t, time.Minute, "market", "unpublish", marketService)
	if res := j.buyer(t, "call", j.service(), "--data", `{"text":"Too late."}`); res.exit == 0 {
		t.Fatal("called an unpublished service")
	}
}
