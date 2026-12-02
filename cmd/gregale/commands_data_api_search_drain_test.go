// adr: 20261129170000 amendment 1 — data-api search drain sets the shared
// drain cron that wakes a parked API to embed queued rows.
package main_test

import (
	"context"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDataAPISearchDrainSetsTheSharedCron(t *testing.T) {
	fake := &hooksAPI{}
	client := newHooksClient(t, fake, "https://api.gregale.example")
	receipt, err := main.SetDataAPISearchDrain(context.Background(), client, "shop-data", "10m")
	if err != nil || receipt.DrainEvery != "10m" || receipt.ChangeHooks || len(fake.crons) != 1 ||
		fake.crons[0].Path != api.DataAPIChangeHooksDrainPath || fake.crons[0].Schedule != "*/10 * * * *" {
		t.Fatalf("drain on: %+v %v %+v", receipt, err, fake.crons)
	}
	if text := main.DataAPISearchDrainText(receipt); !strings.Contains(text, "every 10m") || !strings.Contains(text, "billed run time") {
		t.Fatalf("text %q", text)
	}
	if receipt, err = main.SetDataAPISearchDrain(context.Background(), client, "shop-data", "5m"); err != nil || len(fake.crons) != 1 || fake.crons[0].Schedule != "*/5 * * * *" {
		t.Fatalf("a second call updates the one cron: %+v %v %+v", receipt, err, fake.crons)
	}
	if receipt, err = main.SetDataAPISearchDrain(context.Background(), client, "shop-data", "off"); err != nil || receipt.DrainEvery != "" || len(fake.crons) != 0 {
		t.Fatalf("drain off: %+v %v %+v", receipt, err, fake.crons)
	}
	if _, err := main.SetDataAPISearchDrain(context.Background(), client, "shop-data", "7m"); err == nil {
		t.Fatal("a schedule that does not divide an hour was accepted")
	}
}

func TestDataAPISearchDrainLeavesChangeHooksTheirSchedule(t *testing.T) {
	fake := &hooksAPI{secrets: []api.AppSecretResponse{{Key: "DATA_API_CHANGE_EVENTS_URL", Scope: "default"}},
		crons: []api.CronResponse{{ID: "cron-1", Path: api.DataAPIChangeHooksDrainPath, Schedule: "*/5 * * * *", Enabled: true}}}
	client := newHooksClient(t, fake, "https://api.gregale.example")
	if _, err := main.SetDataAPISearchDrain(context.Background(), client, "shop-data", "off"); err == nil || !strings.Contains(err.Error(), "hooks enable shop-data --drain-every off") {
		t.Fatalf("turning the shared schedule off under hooks: %v", err)
	}
	if len(fake.crons) != 1 {
		t.Fatalf("crons %+v", fake.crons)
	}
	receipt, err := main.SetDataAPISearchDrain(context.Background(), client, "shop-data", "10m")
	if err != nil || !receipt.ChangeHooks || !strings.Contains(main.DataAPISearchDrainText(receipt), "Change hooks share this schedule") {
		t.Fatalf("shared: %+v %v", receipt, err)
	}
}

// Disabling hooks keeps the schedule while the API reports embedded tables,
// or when the platform cannot say whether it does.
func TestDataAPIHooksDisableKeepsTheDrainForEmbeddings(t *testing.T) {
	embedded := &api.DataAPIEmbeddingStatus{Tables: []api.DataAPIEmbeddingTableReport{{Table: "docs", Model: "m"}}}
	for name, tc := range map[string]struct {
		status     *api.DataAPIStatus
		kept       bool
		unverified bool
	}{
		"embedded tables":   {&api.DataAPIStatus{RuntimeReports: api.DataAPIRuntimeReportsAvailable, Embeddings: embedded}, true, false},
		"no embeddings":     {&api.DataAPIStatus{RuntimeReports: api.DataAPIRuntimeReportsAvailable}, false, false},
		"unreadable status": {nil, true, true},
	} {
		fake := &hooksAPI{secrets: []api.AppSecretResponse{{Key: "DATA_API_CHANGE_EVENTS_URL", Scope: "default"}},
			crons:  []api.CronResponse{{ID: "cron-1", Path: api.DataAPIChangeHooksDrainPath, Schedule: "*/5 * * * *", Enabled: true}},
			status: tc.status}
		r, err := main.DisableDataAPIHooks(context.Background(), newHooksClient(t, fake, "https://api.gregale.example"), "shop-data", api.DefaultEnvScope, false)
		if err != nil || r.DrainKept != tc.kept || r.DrainUnverified != tc.unverified || (len(fake.crons) == 1) != tc.kept || (r.DrainEvery != "") != tc.kept {
			t.Errorf("%s: %+v err=%v crons=%+v", name, r, err, fake.crons)
		}
	}
}
