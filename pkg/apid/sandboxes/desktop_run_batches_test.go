// adr: 20261215080439 amendment 10 — batches and schedules of desktop runs:
// what they take, that each kind keeps to its own, and what their runs open.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const desktopBatchRun = `"goal":"Enter invoices/{{file}}","integration_id":"` + recipeIntegration + `","model":"claude-sonnet-5-6","snapshot_id":"` +
	folderSnapshotID + `","files":["invoices"]`

func desktopBatchesFixture(t *testing.T) (*fixture, *batchFakeStore) {
	f, store := batchesFixture(t)
	f.h.DesktopBase, f.h.PreviewDomain, f.h.DesktopRunFiles, f.h.DesktopBatches = true, "preview.example.test", true, true
	return f, store
}

func TestCreateDesktopRunBatch(t *testing.T) {
	f, store := desktopBatchesFixture(t)
	create, key := sandboxes.DesktopRunKind.CreateBatch, &state.APIKey{ID: batchKeyID}
	w := f.batch(create, "", "", `{"run":{`+desktopBatchRun+`},"inputs":[{"file":"a.pdf"},{"file":"b.pdf"}]}`, key)
	if w.Code != http.StatusAccepted || store.batch.Kind != agentstore.RunKindDesktop || !strings.Contains(string(store.batch.Request), "{{file}}") {
		t.Fatalf("create = %d %s, stored %+v", w.Code, w.Body, store.batch)
	}
	if len(store.retained) == 0 {
		t.Error("the batch's files were not renewed")
	}
	for name, tc := range map[string][2]string{
		"an unused name":       {`{"run":{` + desktopBatchRun + `},"inputs":[{"file":"a.pdf","size":"xl"}]}`, api.CodeValidation},
		"a placeholder unset":  {`{"run":{` + desktopBatchRun + `},"inputs":[{}]}`, api.CodeValidation},
		"a page to start at":   {`{"run":{` + desktopBatchRun + `,"start_url":"https://shop.example.com"},"inputs":[{"file":"a.pdf"}]}`, api.CodeValidation},
		"a credential's value": {`{"run":{` + desktopBatchRun + `,"credentials":[{"use":"type","name":"crm","hosts":["crm.example.com"],"value":"hunter2"}]},"inputs":[{"file":"a.pdf"}]}`, api.CodeValidation},
	} {
		if w := f.batch(create, "", "", tc[0], key); w.Code < 400 || !strings.Contains(w.Body.String(), `"`+tc[1]+`"`) {
			t.Errorf("%s = %d %s, want %s", name, w.Code, w.Body, tc[1])
		}
	}
	if w := f.batch(sandboxes.DesktopRunKind.GetBatch, "", "b-1", "", nil); w.Code != http.StatusOK {
		t.Errorf("read = %d %s", w.Code, w.Body)
	}
	if w := f.batch(sandboxes.BrowserRunKind.GetBatch, "", "b-1", "", nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), api.CodeBrowserRunBatchNotFound) {
		t.Errorf("a desktop batch read as a browser one = %d %s", w.Code, w.Body)
	}
	f.h.DesktopBatches = false
	if w := f.batch(create, "", "", `{}`, key); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), api.CodeDesktopRunBatchUnavailable) {
		t.Errorf("switched off = %d %s", w.Code, w.Body)
	}
	// What is stored counts toward limits browser runs share, so it can still
	// be read and ended.
	for name, handle := range map[string]func(sandboxes.RunKind, *sandboxes.Handler, http.ResponseWriter, *http.Request, state.Account){
		"list": sandboxes.RunKind.ListBatches, "get": sandboxes.RunKind.GetBatch, "cancel": sandboxes.RunKind.CancelBatch,
	} {
		w := f.batch(func(h *sandboxes.Handler, w http.ResponseWriter, r *http.Request, a state.Account) {
			handle(sandboxes.DesktopRunKind, h, w, r, a)
		}, "", "b-1", "", nil)
		if w.Code != http.StatusOK {
			t.Errorf("%s while switched off = %d %s", name, w.Code, w.Body)
		}
	}
	if w := f.batch(sandboxes.BrowserRunKind.CreateBatch, "", "", `{"run":{`+batchRun+`},"inputs":[{"product":"mug"}]}`, key); w.Code != http.StatusAccepted ||
		!slices.Equal(store.counted, []string{agentstore.RunKindBrowser}) {
		t.Errorf("a browser batch = %d %s, counted with %v", w.Code, w.Body, store.counted)
	}
}

func TestProcessDesktopRunBatch(t *testing.T) {
	f, store := desktopBatchesFixture(t)
	reset := func() {
		store.batch = agentstore.BrowserRunBatchClaim{ID: "b-1", AccountID: account, Kind: agentstore.RunKindDesktop,
			Key: agentstore.BrowserRunKey{AccountID: account, ID: batchKeyID}, Request: json.RawMessage(`{` + desktopBatchRun + `}`)}
		store.inputs = []map[string]string{{"file": "a.pdf"}, {"file": "b.pdf"}}
		store.created, store.admitted, store.released = nil, nil, nil
		clear(store.failed)
	}
	reset()
	if err := f.h.ProcessBrowserRunBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(store.created) != 2 || store.created[1].Goal != "Enter invoices/b.pdf" || len(store.created[1].InputFiles) != 1 || len(store.failed) != 0 {
		t.Fatalf("started %+v, failed %v", store.created, store.failed)
	}
	for n, a := range store.admitted {
		if a.Browser || a.DesktopResolution == "" || a.WorkspaceSnapshotID != folderSnapshotID || *a.BrowserRunItem != (agentstore.BrowserRunItem{BatchID: "b-1", N: n + 1}) {
			t.Errorf("admitted %+v", a)
		}
	}
	reset()
	f.h.DesktopRunsAllowed = func(state.Account) bool { return false }
	if err := f.h.ProcessBrowserRunBatch(context.Background()); err != nil || store.failed[0] != api.CodeDesktopRunItemRunNotStarted {
		t.Errorf("desktop runs off for the account: %v, failed %v", err, store.failed)
	}
	// An apid without the switch leaves desktop rows alone.
	reset()
	f.h.DesktopRunsAllowed, f.h.DesktopBatches = nil, false
	if _ = f.h.ProcessBrowserRunBatch(context.Background()); len(store.created) != 0 || len(store.failed) != 0 || len(store.released) != 0 {
		t.Errorf("switched off, but started %+v, failed %v, released %v", store.created, store.failed, store.released)
	}
	// Until their day is over.
	store.batch.Age = 25 * time.Hour
	if err := f.h.ProcessBrowserRunBatch(context.Background()); err != nil || len(store.created) != 0 || store.failed[0] != api.CodeDesktopRunItemWaitExpired {
		t.Errorf("switched off for a day: %v, started %+v, failed %v", err, store.created, store.failed)
	}
}

func TestDesktopRunSchedule(t *testing.T) {
	f, store := desktopBatchesFixture(t)
	put := sandboxes.DesktopRunKind.PutSchedule
	body := `{"cron":"0 9 * * 1-5","run":{"goal":"Export the leads","integration_id":"` + recipeIntegration + `","model":"m"}}`
	if w := f.batch(put, "", "leads", body, nil); w.Code != http.StatusOK || store.schedule.Kind != agentstore.RunKindDesktop || store.schedule.NextAt == nil {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	if w := f.batch(sandboxes.BrowserRunKind.GetSchedule, "", "leads", "", nil); w.Code != http.StatusNotFound {
		t.Errorf("a desktop schedule read as a browser one = %d %s", w.Code, w.Body)
	}
	if w := f.batch(sandboxes.DesktopRunKind.GetSchedule, "", "none", "", nil); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), api.CodeDesktopRunScheduleNotFound) {
		t.Errorf("an unknown schedule = %d %s", w.Code, w.Body)
	}
	store.schedule.Kind = agentstore.RunKindBrowser
	if w := f.batch(put, "", "leads", body, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), api.CodeRunScheduleNameTaken) {
		t.Errorf("a browser schedule's name = %d %s", w.Code, w.Body)
	}
	store.due = agentstore.BrowserRunDue{AccountID: account, Name: "leads", Kind: agentstore.RunKindDesktop, Cron: "0 9 * * *", Timezone: "UTC",
		Request: json.RawMessage(`{"goal":"Export the leads"}`),
		Key:     agentstore.BrowserRunKey{AccountID: account, ID: batchKeyID}}
	if err := f.h.ProcessBrowserRunSchedule(context.Background()); err != nil || store.outcome != "fired" {
		t.Errorf("due: %v, %q", err, store.outcome)
	}
	store.due.Late = 2 * time.Hour
	if err := f.h.ProcessBrowserRunSchedule(context.Background()); err != nil || store.outcome != "skipped "+api.SandboxBrowserRunScheduleMissed {
		t.Errorf("late: %v, %q", err, store.outcome)
	}
}

// Amendment 9: a schedule's files outlive the time until its next run, however
// long that is, and when a time is skipped too.
func TestDesktopRunScheduleKeepsItsFiles(t *testing.T) {
	f, store := desktopBatchesFixture(t)
	put := sandboxes.DesktopRunKind.PutSchedule
	run := `"run":{"goal":"Enter the orders","integration_id":"` + recipeIntegration + `","model":"m","snapshot_id":"` + folderSnapshotID + `"}`
	keptAfter := func(from time.Time) string {
		return folderSnapshotID + " " + from.Add(30*24*time.Hour).UTC().Format(time.RFC3339)
	}
	if w := f.batch(put, "", "yearly", `{"cron":"0 9 1 1 *",`+run+`}`, nil); w.Code != http.StatusOK || !slices.Contains(store.retained, keptAfter(*store.schedule.NextAt)) {
		t.Fatalf("put = %d %s, kept %v past %v", w.Code, w.Body, store.retained, store.schedule.NextAt)
	}
	_, next, err := api.NextSandboxBrowserRun("0 9 1 1 *", "UTC", f.now)
	if err != nil {
		t.Fatal(err)
	}
	for _, late := range []time.Duration{0, 2 * time.Hour} {
		store.retained = nil
		store.due = agentstore.BrowserRunDue{AccountID: account, Name: "yearly", Kind: agentstore.RunKindDesktop, Cron: "0 9 1 1 *", Timezone: "UTC",
			Request: store.schedule.Request, Late: late}
		if err := f.h.ProcessBrowserRunSchedule(context.Background()); err != nil || !slices.Equal(store.retained, []string{keptAfter(next)}) {
			t.Errorf("%s late: %v, kept %v", late, err, store.retained)
		}
	}
	// Files that are gone do not hold the slot: its run fails and says why.
	store.snapshotGone, store.outcome, store.due.Late = true, "", 0
	if err := f.h.ProcessBrowserRunSchedule(context.Background()); err != nil || store.outcome != "fired" {
		t.Errorf("files gone: %v, %q", err, store.outcome)
	}
}
