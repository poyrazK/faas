package apidserver_test

// adr: 20270101182500

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func TestInsightImports(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	const base = analyticsSourcesBase + "/imports"
	call := func(method, path string, body, out any, want int, code string) {
		t.Helper()
		res := e.Do(t, method, path, body, nil)
		if res.Code != want || (code != "" && !strings.Contains(res.Body.String(), `"`+code+`"`)) {
			t.Fatalf("%s %s = %d %s; want %d %s", method, path, res.Code, res.Body, want, code)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	start := api.StartInsightImportRequest{Fingerprint: strings.Repeat("a", 64), Settings: strings.Repeat("b", 64), Name: "events.jsonl"}
	call(http.MethodPost, base, start, nil, http.StatusForbidden, api.CodeForbidden)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AnalyticsImport)

	bad := start
	bad.Fingerprint = "abc"
	call(http.MethodPost, base, bad, nil, http.StatusUnprocessableEntity, "")
	old := time.Now().AddDate(0, 0, -200)
	bad = start
	bad.Until = &old
	call(http.MethodPost, base, bad, nil, http.StatusUnprocessableEntity, "")

	var imp, again api.InsightImport
	call(http.MethodPost, base, start, &imp, http.StatusOK, "")
	call(http.MethodPost, base, start, &again, http.StatusOK, "")
	if again.ID != imp.ID || imp.Status != "running" || time.Since(imp.From) > 90*24*time.Hour {
		t.Fatalf("imports = %+v %+v", imp, again)
	}
	bad = start
	bad.Settings = strings.Repeat("c", 64)
	call(http.MethodPost, base, bad, nil, http.StatusConflict, "analytics_import_exists")

	at := time.Now().UTC().AddDate(0, 0, -20)
	batch := api.InsightImportBatchRequest{Last: true, Identities: []api.InsightImportIdentity{{AnonymousID: "u2", Subject: "u1"}}, Events: []api.InsightImportEvent{
		{Name: "signup", At: at, Subject: "u1", Properties: map[string]string{"plan": "pro"}},
		{Name: "signup", At: at, Subject: "u2", CustomerRef: "nobody"},
		{Name: "signup", At: at, CustomerID: customer},
		{Name: "signup", At: at, CustomerRef: "nobody"},
		{Name: "signup", At: old, Subject: "u1"},
		{Name: "gregale.request", At: at, Subject: "u1"},
		{Name: "signup", At: at, Subject: "u1", Properties: map[string]string{"plan": "a\x00b"}},
	}}
	batches := base + "/" + imp.ID + "/batches"
	call(http.MethodPost, batches, api.InsightImportBatchRequest{Batch: 3, Events: batch.Events}, nil, http.StatusConflict, "analytics_import_out_of_order")
	call(http.MethodPost, batches, api.InsightImportBatchRequest{}, nil, http.StatusBadRequest, "")
	call(http.MethodPost, batches, api.InsightImportBatchRequest{Identities: make([]api.InsightImportIdentity, 101), Last: true}, nil, http.StatusBadRequest, "")
	call(http.MethodPost, base+"/nope/batches", batch, nil, http.StatusNotFound, "")
	var res api.InsightImportBatchResult
	call(http.MethodPost, batches, batch, &res, http.StatusOK, "")
	if res.Accepted != 3 || res.Dropped != (api.InsightImportDropped{Invalid: 3, UnknownCustomer: 1}) || res.Import.Status != "complete" {
		t.Fatalf("batch = %+v", res)
	}
	call(http.MethodPost, batches, batch, &res, http.StatusOK, "")
	if !res.Replayed || res.Import.Accepted != 3 {
		t.Fatalf("replay = %+v", res)
	}

	var series api.InsightEventSeries
	call(http.MethodGet, analyticsSourcesBase+"/events?event=signup&unit=subject&from="+at.AddDate(0, 0, -1).Format(time.RFC3339), nil, &series, http.StatusOK, "")
	if len(series.Points) != 1 || series.Points[0].Units != 1 {
		t.Fatalf("series = %+v; want the two identifiers as one user", series)
	}
	var list api.InsightImportList
	call(http.MethodGet, base, nil, &list, http.StatusOK, "")
	if len(list.Imports) != 1 || list.Allowance != (api.InsightImportAllowance{Limit: api.PlanPro.FlagEventsPerMonth(), Used: 3}) ||
		strings.Join(list.Names.Events, " ") != "signup" || list.Names.EventsMax != api.AnalyticsImportEventNamesMax || strings.Join(list.Names.Properties, " ") != "plan" {
		t.Fatalf("list = %+v", list)
	}

	// Undoing works with the import flag off.
	(*e.S()).SeedPlatformFlag(platformflags.AnalyticsImport, platformflags.Definition{})
	var gone api.InsightImportDeletion
	call(http.MethodDelete, base+"/"+imp.ID, nil, &gone, http.StatusOK, "")
	if gone != (api.InsightImportDeletion{Deleted: 3, Done: true}) {
		t.Fatalf("delete = %+v", gone)
	}
	call(http.MethodDelete, base+"/"+imp.ID, nil, nil, http.StatusNotFound, "")
}

func TestInsightImportsNeedAPlanThatKeepsAnalytics(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanFree)
	if res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/imports", nil, nil); res.Code != http.StatusPaymentRequired {
		t.Fatalf("Free = %d %s; want 402", res.Code, res.Body)
	}
}
