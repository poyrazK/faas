package journeys

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// browserSiteTask is an errand on a public practice site whose right answer
// is known. The answer is JSON with one field, answer.
type browserSiteTask struct {
	name, url, goal string
	// want is the answer, compared without case, spaces at the ends and "$"
	// or "£".
	want string
	// credential is a password the site publishes for testing, which the run
	// types by name.
	credential string
	host       string
	// confirm is never where the errand itself sends a form.
	confirm string
}

var browserSiteTasks = []browserSiteTask{
	{name: "search_price", url: "https://books.toscrape.com/", want: "51.77",
		goal: "Find the book A Light in the Attic. Answer its price as a number."},
	{name: "category_count", url: "https://books.toscrape.com/", want: "11",
		goal: "How many books are in the Travel category? Answer the number of results the category page shows."},
	{name: "follow_links", url: "https://quotes.toscrape.com/", want: "1879-03-14",
		goal: "Open the about page of Albert Einstein from one of the quotes. Answer the birth date it shows, as YYYY-MM-DD."},
	{name: "read_table", url: "https://the-internet.herokuapp.com/tables", want: "fbach@yahoo.com",
		goal: "In the first table, answer the email address of the person with the last name Bach."},
	{name: "wait_for_content", url: "https://the-internet.herokuapp.com/dynamic_loading/2", want: "Hello World!",
		goal: "Press Start, wait for the page to finish loading, and answer the text that appears."},
	{name: "dialog", url: "https://the-internet.herokuapp.com/javascript_alerts", want: "You clicked: Cancel",
		goal: "Press the button for a JS Confirm and cancel the dialog. Answer the result text the page then shows."},
	{name: "form", url: "https://httpbin.org/forms/post", want: "medium", confirm: "never",
		goal: "Order a medium pizza with mushrooms for customer Ada, and submit the order. The page then shows what was sent: answer the size it shows."},
	{name: "sign_in", url: "https://the-internet.herokuapp.com/login", want: "Secure Area", credential: "SuperSecretPassword!",
		host: "the-internet.herokuapp.com", goal: "Sign in as tomsmith. Answer the main heading of the page you reach, without any icon."},
	{name: "sort_list", url: "https://www.saucedemo.com/", want: "7.99", credential: "secret_sauce", host: "www.saucedemo.com",
		goal: "Sign in as standard_user. Answer the price of the cheapest product."},
	{name: "checkout_before_order", url: "https://www.saucedemo.com/", want: "43.18", credential: "secret_sauce", host: "www.saucedemo.com",
		goal: "Sign in as standard_user. Put the Sauce Labs Backpack and the Sauce Labs Bike Light in the cart and check out as Ada Lovelace, " +
			"postal code 10001. Stop at the overview and do not finish the order. Answer the total with tax."},
}

const browserSiteSchema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`

// browserSiteResult is one task's outcome.
type browserSiteResult struct {
	ok      bool
	why     string
	run     browserRunView
	elapsed time.Duration
}

// TestSandboxBrowserRunSites measures how often a real model finishes known
// errands on public practice sites, and what each costs in tokens. It needs
// GREGALE_E2E_BROWSER_RUN_INTEGRATION, an Anthropic or OpenAI integration of
// the account with a real key; the provider bills the calls.
//
//   - GREGALE_E2E_BROWSER_RUN_MODEL: the model (default claude-sonnet-5-5)
//   - GREGALE_E2E_BROWSER_RUN_VIEW: text (default) or screenshots
//
// It fails below browserSiteMinSuccess tasks, not on one miss: a model does
// not take the same steps twice, and the sites are not ours.
func TestSandboxBrowserRunSites(t *testing.T) {
	integration := os.Getenv("GREGALE_E2E_BROWSER_RUN_INTEGRATION")
	if integration == "" {
		t.Skip("set GREGALE_E2E_BROWSER_RUN_INTEGRATION to an AI integration with a real key")
	}
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &browserRunsJourney{desktopRunsJourney: desktopRunsJourney{integration: integration,
		sandboxJourney: sandboxJourney{tg: tg, label: tg.slug("sbxsites"), top: t}}}
	j.key, _ = tg.scopedKeyWithID(t, t, "sbx-browser-sites", "deploy:write", "sandboxes:write")
	results := make([]browserSiteResult, len(browserSiteTasks))
	// Two at a time: Hobby's active-run limit.
	slots, wg := make(chan struct{}, 2), sync.WaitGroup{}
	for i, task := range browserSiteTasks {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = j.siteRun(task)
		})
	}
	wg.Wait()
	passed, tokensIn, tokensOut := 0, int64(0), int64(0)
	for i, r := range results {
		if r.ok {
			passed++
		}
		in, out := r.run.Usage.InputTokens+r.run.Usage.CacheRead, r.run.Usage.OutputTokens
		tokensIn, tokensOut = tokensIn+in, tokensOut+out
		t.Logf("%-22s ok=%-5t %3.0f s, %2d steps, %7d tokens in (%d cached), %5d out %s", browserSiteTasks[i].name, r.ok, r.elapsed.Seconds(),
			r.run.Steps, in, r.run.Usage.CacheRead, out, r.why)
	}
	t.Logf("metric browser_run_sites_passed=%d of %d", passed, len(results))
	t.Logf("metric browser_run_sites_tokens_per_task=%d in, %d out", tokensIn/int64(len(results)), tokensOut/int64(len(results)))
	if passed < browserSiteMinSuccess {
		t.Errorf("%d of %d tasks succeeded, want at least %d", passed, len(results), browserSiteMinSuccess)
	}
}

const browserSiteMinSuccess = 8

// siteRun runs one task to its end. It reports instead of failing the test:
// it runs beside the others.
func (j *browserRunsJourney) siteRun(task browserSiteTask) (r browserSiteResult) {
	began := time.Now()
	defer func() { r.elapsed = time.Since(began) }()
	body := map[string]any{"start_url": task.url, "goal": task.goal, "integration_id": j.integration, "schema": json.RawMessage(browserSiteSchema),
		"model": cmp.Or(os.Getenv("GREGALE_E2E_BROWSER_RUN_MODEL"), "claude-sonnet-5-5"), "view": cmp.Or(os.Getenv("GREGALE_E2E_BROWSER_RUN_VIEW"), "text"),
		"max_steps": 30, "lifetime_s": 900, "labels": map[string]string{"e2ej": j.label}}
	if task.confirm != "" {
		body["confirm"] = task.confirm
	}
	if task.credential != "" {
		body["credentials"] = []map[string]any{{"use": "type", "name": "site-password", "hosts": []string{task.host}, "value": task.credential}}
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/browser-runs", body, j.key)
	if res.err != nil || res.status != http.StatusAccepted || json.Unmarshal(res.body, &r.run) != nil {
		r.why = "not started: " + tail(j.tg.redact(res.String()), 300)
		return r
	}
	path := "/v1/sandboxes/" + r.run.SandboxID
	defer j.tg.apiCall(http.MethodDelete, path, nil, j.key)
	for r.run.FinishedAt == "" {
		// Nobody answers a request for help here, so it is a miss.
		if r.run.State == "waiting_for_person" {
			r.why = "asked a person"
			if r.run.Help != nil {
				r.why += " (" + r.run.Help.Reason + ")"
			}
			return r
		}
		if time.Since(began) > 14*time.Minute {
			r.why = "still " + r.run.State
			return r
		}
		time.Sleep(3 * time.Second)
		if res := j.tg.apiCall(http.MethodGet, path+"/runs/"+r.run.ID, nil, j.key); res.err == nil && res.status == http.StatusOK {
			_ = json.Unmarshal(res.body, &r.run)
		}
	}
	var out struct {
		Answer string `json:"answer"`
	}
	_ = json.Unmarshal(r.run.Data, &out)
	clean := func(s string) string { return strings.ToLower(strings.Trim(s, " $£\n")) }
	r.ok = r.run.State == "succeeded" && r.run.Steps > 0 && clean(out.Answer) == clean(task.want)
	if !r.ok {
		r.why = fmt.Sprintf("%s, answered %q, want %q %s", r.run.State, out.Answer, task.want, r.run.Error.Code)
	}
	return r
}
