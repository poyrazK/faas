//go:build !no_pg

// adr: 20261230093736
package apidserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestIssueBrowserSourceMaps(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	app, other := apidserver.SeedPGApp(t, e, "maps-shop"), apidserver.SeedPGApp(t, e, "maps-other")
	const site, script = "https://shop.example", "/assets/index-BsK2a9f1.js"
	raw, err := os.ReadFile("../../issues/testdata/browser/index-BsK2a9f1.js.map")
	if err != nil {
		t.Fatal(err)
	}
	old, live := apidserver.IssueSeedDeployment(t, e, app, 1), apidserver.IssueSeedDeployment(t, e, app, 2)
	third, foreign := apidserver.IssueSeedDeployment(t, e, app, 3), apidserver.IssueSeedDeployment(t, e, other, 4)
	if _, err := (*e.Pool()).Exec(t.Context(), "UPDATE deployments SET status='live', traffic_percent=100 WHERE id=$1", live.ID); err != nil {
		t.Fatal(err)
	}
	path := func(deployment string) string {
		return "/v1/apps/" + app.Slug + "/deployments/" + deployment + "/issue-browser-source-maps"
	}
	publish := func(want int, deployment, script, digest string, content []byte) {
		t.Helper()
		w := e.Do(t, "PUT", path(deployment), api.PublishIssueBrowserSourceMapsRequest{Maps: []api.IssueBrowserSourceMapUpload{{Path: script, BundleSHA256: strings.Repeat(digest, 64), Map: json.RawMessage(content)}}}, nil)
		if w.Code != want {
			t.Fatalf("publish = %d, want %d: %s", w.Code, want, w.Body)
		}
	}
	key := apidserver.IssueDecode[api.IssueBrowserKey](t, e.Do(t, "POST", "/v1/apps/"+app.Slug+"/issue-browser-keys",
		api.CreateIssueBrowserKeyRequest{Name: "web", AllowedOrigins: []string{site}}, nil), http.StatusCreated)
	// report sends the fixture's error and returns its first stored frame's file.
	report := func() string {
		t.Helper()
		event := browserError("no price")
		event.StackTrace = "TypeError: no price\n    at o (" + site + script + ":1:88)\n    at " + site + script + ":1:43"
		got := apidserver.IssueDecode[api.IssueBrowserEventsResponse](t, e.Do(t, "POST", browserIngestPath, api.IngestIssueBrowserEventsRequest{Events: []api.IssueBrowserEvent{event}},
			map[string]string{"Authorization": "Bearer " + key.Key, "Origin": site}), http.StatusOK)
		if got.Accepted != 1 {
			t.Fatalf("report = %+v", got)
		}
		var file string
		if err := (*e.Pool()).QueryRow(t.Context(), "SELECT payload->'frames'->0->>'file' FROM issue_events WHERE app_id=$1 AND event_id=$2", app.ID, event.EventID).Scan(&file); err != nil {
			t.Fatal(err)
		}
		return file
	}
	unmapped := site + script

	publish(http.StatusBadRequest, live.ID, script, "a", []byte(`{"version":3,"sources":["a.js"],"names":[],"mappings":"!"}`))
	publish(http.StatusBadRequest, live.ID, script+"?v=1", "a", raw)
	publish(http.StatusNotFound, foreign.ID, script, "a", raw)
	if got := report(); got != unmapped {
		t.Fatalf("without a map = %q", got)
	}
	// A page of an older release: every release with the path served the same script.
	publish(http.StatusOK, old.ID, script, "a", raw)
	if got := report(); got != "src/cart.js" {
		t.Fatalf("with the older release's map = %q", got)
	}
	// Two releases served different scripts there, so neither is trusted.
	publish(http.StatusOK, third.ID, script, "b", raw)
	if got := report(); got != unmapped {
		t.Fatalf("with two candidates = %q", got)
	}
	publish(http.StatusOK, live.ID, script, "c", raw)
	if got := report(); got != "src/cart.js" {
		t.Fatalf("with its own map = %q", got)
	}
	count := func(query string) (n int) {
		t.Helper()
		if err := (*e.Pool()).QueryRow(t.Context(), query, app.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const files, releases = "SELECT count(*) FROM issue_browser_source_map_files WHERE app_id=$1", "SELECT count(DISTINCT deployment_id) FROM issue_browser_source_maps WHERE app_id=$1"
	if n := count(files); n != 1 {
		t.Fatalf("one map is stored %d times", n)
	}
	list := apidserver.IssueDecode[api.ListIssueBrowserSourceMapsResponse](t, e.Do(t, "GET", path(live.ID), nil, nil), http.StatusOK)
	if len(list.Items) != 1 || list.Items[0].Path != script || list.Items[0].SizeBytes == 0 {
		t.Fatalf("list = %+v", list.Items)
	}

	// The oldest release makes room; the one with traffic keeps its maps.
	for i := range api.IssueBrowserSourceMapDeploymentsMax {
		publish(http.StatusOK, apidserver.IssueSeedDeployment(t, e, app, 10+i).ID, fmt.Sprintf("/assets/%d.js", i), "d", raw)
	}
	if n := count(releases); n != api.IssueBrowserSourceMapDeploymentsMax {
		t.Fatalf("releases with maps = %d", n)
	}
	if got := report(); got != "src/cart.js" {
		t.Fatalf("the live release lost its map: %q", got)
	}

	if w := e.Do(t, "DELETE", path(live.ID), nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body)
	}
	if w := e.Do(t, "DELETE", path(live.ID), nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d", w.Code)
	}
}
