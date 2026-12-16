// adr: 20261130160000 — data-api cron schedules jobs on platform app crons
// and keeps their definitions as sealed app secrets.
package main_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// jobsAPI fakes the routes data-api cron uses: the app, its secrets, crons,
// cron runs, alert rules, notification channels and the fresh restart.
type jobsAPI struct {
	mu        sync.Mutex
	secrets   map[string]string
	crons     []api.CronResponse
	alerts    []api.AlertRuleResponse
	created   []api.CreateAlertRuleRequest
	runs      []api.CronRun
	fired     []string
	restarts  int
	parked    bool
	alertsOff bool
	// alertsForbidden answers alert-rule reads 403, as for an org role
	// that cannot list them.
	alertsForbidden bool
	nextID          int
}

func (f *jobsAPI) id(prefix string) string {
	f.nextID++
	return prefix + "-" + strconv.Itoa(f.nextID)
}

func newJobsClient(t *testing.T, fake *jobsAPI) *api.Client {
	t.Helper()
	if fake.secrets == nil {
		fake.secrets = map[string]string{}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		path := r.URL.Path
		switch {
		case path == "/v1/apps/shop-data" && r.Method == http.MethodGet:
			app := api.AppResponse{ID: "app-1", Slug: "shop-data", Status: "active"}
			if fake.parked {
				app.Status = "evicted_cold"
			}
			_ = json.NewEncoder(w).Encode(app)
		case strings.HasPrefix(path, "/v1/apps/shop-data/secrets/") && r.Method == http.MethodPut:
			var req struct {
				Value string `json:"value"`
			}
			_ = json.Unmarshal(body, &req)
			fake.secrets[strings.TrimPrefix(path, "/v1/apps/shop-data/secrets/")] = req.Value
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(path, "/v1/apps/shop-data/secrets/") && r.Method == http.MethodDelete:
			delete(fake.secrets, strings.TrimPrefix(path, "/v1/apps/shop-data/secrets/"))
			w.WriteHeader(http.StatusNoContent)
		case path == "/v1/apps/shop-data/restart":
			fake.restarts++
			if fake.parked {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"app_not_running","status":409}`))
				return
			}
			_ = json.NewEncoder(w).Encode(api.AppRestartResponse{})
		case path == "/v1/crons" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(fake.crons)
		case path == "/v1/crons" && r.Method == http.MethodPost:
			var req api.CreateCronRequest
			_ = json.Unmarshal(body, &req)
			if len(req.Command) == 0 && (req.TimeoutSeconds != 0 || req.CommandShell || req.MaxOutputBytes != 0) {
				// apid refuses command options on a path cron (handlers_ext.go).
				api.WriteProblem(w, api.ErrValidation("command options require a non-empty command"))
				return
			}
			cron := api.CronResponse{ID: fake.id("cron"), AppID: req.AppID, Schedule: req.Schedule, Path: req.Path, Timezone: "UTC", Enabled: true, TimeoutSeconds: req.TimeoutSeconds, SkipIfRunning: req.SkipIfRunning != nil && *req.SkipIfRunning}
			fake.crons = append(fake.crons, cron)
			_ = json.NewEncoder(w).Encode(cron)
		case strings.HasSuffix(path, "/run") && r.Method == http.MethodPost:
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/crons/"), "/run")
			fake.fired = append(fake.fired, id)
			done := time.Now().Add(time.Second)
			duration := int64(42)
			fake.runs = append([]api.CronRun{{ID: fake.id("run"), StartedAt: time.Now(), CompletedAt: &done, DurationMs: &duration, Outcome: api.CronRunFailed, Error: "HTTP 500"}}, fake.runs...)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.FireCronResponse{RequestID: "req-1", CronID: id, Status: "queued"})
		case strings.HasSuffix(path, "/runs"):
			_ = json.NewEncoder(w).Encode(api.ListCronRunsResponse{Runs: fake.runs})
		case strings.HasPrefix(path, "/v1/crons/"):
			id := strings.TrimPrefix(path, "/v1/crons/")
			i := slices.IndexFunc(fake.crons, func(c api.CronResponse) bool { return c.ID == id })
			if r.Method == http.MethodDelete {
				fake.crons = slices.Delete(fake.crons, i, i+1)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			var req api.UpdateCronRequest
			_ = json.Unmarshal(body, &req)
			fake.crons[i].Schedule, fake.crons[i].Path = *req.Schedule, *req.Path
			_ = json.NewEncoder(w).Encode(fake.crons[i])
		case path == "/v1/apps/shop-data/alerts" && fake.alertsForbidden:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"forbidden","status":403}`))
		case path == "/v1/apps/shop-data/alerts" && fake.alertsOff:
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"code":"plan_alert_rules_not_allowed","status":402}`))
		case path == "/v1/apps/shop-data/alerts" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(fake.alerts)
		case path == "/v1/apps/shop-data/alerts" && r.Method == http.MethodPost:
			var req api.CreateAlertRuleRequest
			_ = json.Unmarshal(body, &req)
			fake.created = append(fake.created, req)
			rule := api.AlertRuleResponse{ID: fake.id("rule"), Name: req.Name, CronID: req.CronID, ChannelIDs: req.ChannelIDs}
			fake.alerts = append(fake.alerts, rule)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(rule)
		case strings.HasPrefix(path, "/v1/apps/shop-data/alerts/") && r.Method == http.MethodDelete:
			id := strings.TrimPrefix(path, "/v1/apps/shop-data/alerts/")
			fake.alerts = slices.DeleteFunc(fake.alerts, func(a api.AlertRuleResponse) bool { return a.ID == id })
			w.WriteHeader(http.StatusNoContent)
		case path == "/v1/notification-channels":
			_ = json.NewEncoder(w).Encode([]api.NotificationChannelResponse{{ID: "ch-1", Name: "ops-email", Kind: "email"}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return api.NewClient(server.URL, "test-token")
}

func TestDataAPIJobSpecValidatesFlags(t *testing.T) {
	spec, err := main.DataAPIJobSpecFromFlags("cleanup", "api.delete_expired", `{"days":30}`, "", "0 3 * * *", "", "ops-email", 2)
	if err != nil || string(spec.Args) != `{"days":30}` || spec.Alert[0] != "ops-email" || spec.AlertAfter != 2 {
		t.Fatalf("%+v %v", spec, err)
	}
	if off, err := main.DataAPIJobSpecFromFlags("cleanup", "api.f", "", "", "0 3 * * *", "", "off", 1); err != nil || off.Alert == nil || len(off.Alert) != 0 {
		t.Fatalf("--alert off: %+v %v", off, err)
	}
	for _, tc := range []struct{ name, call, args, as, schedule, want string }{
		{"Cleanup", "api.f", "", "", "0 3 * * *", "job name"},
		{"clean-up", "api.f", "", "", "0 3 * * *", "job name"},
		{"cleanup", "f", "", "", "0 3 * * *", "SCHEMA.FUNCTION"},
		{"cleanup", "api.F", "", "", "0 3 * * *", "SCHEMA.FUNCTION"},
		{"cleanup", "api.f", "[1]", "", "0 3 * * *", "JSON object"},
		{"cleanup", "api.f", `{"x":"` + strings.Repeat("a", api.DataAPIJobArgsMaxBytes) + `"}`, "", "0 3 * * *", "at most"},
		{"cleanup", "api.f", "", "a\nb", "0 3 * * *", "--as"},
		{"cleanup", "api.f", "", "", "@daily", "5 fields"},
	} {
		if _, err := main.DataAPIJobSpecFromFlags(tc.name, tc.call, tc.args, tc.as, tc.schedule, "", "", 1); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: %v, want %q", tc, err, tc.want)
		}
	}
}

func TestDataAPICronAddStoresTheJobAndSchedulesIt(t *testing.T) {
	fake := &jobsAPI{}
	client := newJobsClient(t, fake)
	ctx := context.Background()
	spec := main.DataAPIJobSpec{Name: "digest", Function: "api.send_digest", Subject: "svc digest", Schedule: "0 8 * * 1", Args: json.RawMessage(`{"days":7}`), Alert: []string{"ops-email"}, AlertAfter: 2}
	receipt, err := main.DataAPICronAdd(ctx, client, "shop-data", spec)
	if err != nil || !receipt.Created || !receipt.Restarted || fake.restarts != 1 {
		t.Fatalf("%+v %v restarts=%d", receipt, err, fake.restarts)
	}
	if got := fake.secrets["DATA_API_JOB_DIGEST"]; got != `{"function":"api.send_digest","args":{"days":7},"subject":"svc digest"}` {
		t.Fatalf("definition %s", got)
	}
	cron := fake.crons[0]
	if cron.Path != "/__gregale/jobs/digest?as=svc+digest&call=api.send_digest" || cron.Schedule != "0 8 * * 1" || cron.TimeoutSeconds != 0 || !cron.SkipIfRunning {
		t.Fatalf("cron %+v", cron)
	}
	if p := api.ValidateCronPath(cron.Path); p != nil {
		t.Fatalf("the job path is not a valid cron path: %v", p)
	}
	rule := fake.created[0]
	if rule.Name != "data-api-job-digest" || rule.Metric != "failed_invocations" || rule.FailureSource != "cron" || rule.CronID != cron.ID ||
		rule.Comparison != "gte" || rule.Threshold != 2 || rule.WindowSpec != "24h" || rule.ChannelIDs[0] != "ch-1" {
		t.Fatalf("alert %+v", rule)
	}
	text := main.DataAPICronAddText(receipt)
	for _, want := range []string{`Scheduled job digest on shop-data: "0 8 * * 1" calls api.send_digest as svc digest.`, "Failed runs alert", "gregale data-api cron run shop-data digest"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text %q lacks %q", text, want)
		}
	}

	// Rerunning updates the same cron and, without --alert, keeps the alert.
	fake.parked = true
	spec.Schedule, spec.Alert = "0 9 * * 1", nil
	again, err := main.DataAPICronAdd(ctx, client, "shop-data", spec)
	if err != nil || again.Created || !again.Parked || len(fake.crons) != 1 || fake.crons[0].Schedule != "0 9 * * 1" || len(fake.alerts) != 1 || again.Job.AlertRuleID == "" {
		t.Fatalf("%+v %v crons=%+v alerts=%+v", again, err, fake.crons, fake.alerts)
	}
	if !strings.Contains(main.DataAPICronAddText(again), "parked") {
		t.Fatalf("parked note missing: %q", main.DataAPICronAddText(again))
	}
	spec.Alert = []string{}
	if _, err := main.DataAPICronAdd(ctx, client, "shop-data", spec); err != nil || len(fake.alerts) != 0 {
		t.Fatalf("--alert off: %v %+v", err, fake.alerts)
	}
	spec.Alert = []string{"pager"}
	if _, err := main.DataAPICronAdd(ctx, client, "shop-data", spec); err == nil || !strings.Contains(err.Error(), "gregale alert channel create") {
		t.Fatalf("unknown channel: %v", err)
	}
	// A failed lookup is not "no such job": rerunning must not add a
	// second cron for the existing one.
	spec.Alert = nil
	fake.alertsForbidden = true
	if _, err := main.DataAPICronAdd(ctx, client, "shop-data", spec); err == nil || len(fake.crons) != 1 {
		t.Fatalf("failed lookup: %v, crons=%+v", err, fake.crons)
	}
}

func TestDataAPICronListRunAndRemove(t *testing.T) {
	fake := &jobsAPI{crons: []api.CronResponse{
		{ID: "cron-drain", Path: api.DataAPIChangeHooksDrainPath, Schedule: "*/10 * * * *", Enabled: true},
		{ID: "cron-9", Path: "/__gregale/jobs/cleanup?call=api.delete_expired", Schedule: "0 3 * * *", Timezone: "Europe/Istanbul", Enabled: true, LastFiredAt: "2026-11-30T00:00:00Z"},
	}, alerts: []api.AlertRuleResponse{{ID: "rule-9", Name: "data-api-job-cleanup", CronID: "cron-9"}}}
	fake.secrets = map[string]string{"DATA_API_JOB_CLEANUP": `{"function":"api.delete_expired"}`}
	client := newJobsClient(t, fake)
	ctx := context.Background()

	jobs, err := main.DataAPIJobs(ctx, client, "shop-data")
	if err != nil || len(jobs) != 1 || jobs[0].Name != "cleanup" || jobs[0].Function != "api.delete_expired" || jobs[0].AlertRuleID != "rule-9" {
		t.Fatalf("%+v %v", jobs, err)
	}
	if text := main.DataAPICronListText("shop-data", jobs); !strings.Contains(text, `"0 3 * * *" Europe/Istanbul`) || !strings.Contains(text, "api.delete_expired") {
		t.Fatalf("list %q", text)
	}
	if text := main.DataAPICronListText("shop-data", nil); !strings.Contains(text, "gregale data-api cron add shop-data") {
		t.Fatalf("empty list %q", text)
	}

	run, err := main.DataAPICronRun(ctx, client, "shop-data", "cleanup", time.Second, time.Millisecond, time.Now)
	if err != nil || run == nil || run.Outcome != api.CronRunFailed || fake.fired[0] != "cron-9" {
		t.Fatalf("%+v %v", run, err)
	}
	if text := main.DataAPICronRunText("shop-data", "cleanup", run); !strings.Contains(text, "failed after 42ms: HTTP 500") || !strings.Contains(text, "gregale logs shop-data") {
		t.Fatalf("run text %q", text)
	}
	runs, err := main.DataAPICronRuns(ctx, client, "shop-data", "cleanup", 20)
	if err != nil || len(runs) != 1 || !strings.Contains(main.DataAPICronRunsText("cleanup", runs), "failed") {
		t.Fatalf("%+v %v", runs, err)
	}
	if _, err := main.DataAPICronRun(ctx, client, "shop-data", "missing", 0, time.Millisecond, time.Now); err == nil || !strings.Contains(err.Error(), "cron list shop-data") {
		t.Fatalf("missing job: %v", err)
	}

	if err := main.DataAPICronRemove(ctx, client, "shop-data", "cleanup"); err != nil {
		t.Fatal(err)
	}
	if len(fake.crons) != 1 || fake.crons[0].ID != "cron-drain" || len(fake.alerts) != 0 || len(fake.secrets) != 0 {
		t.Fatalf("after remove: crons=%+v alerts=%+v secrets=%v", fake.crons, fake.alerts, fake.secrets)
	}
}

func TestDataAPIJobsListWithoutAlertRules(t *testing.T) {
	fake := &jobsAPI{alertsOff: true, crons: []api.CronResponse{{ID: "cron-1", Path: "/__gregale/jobs/cleanup?call=api.f", Schedule: "0 3 * * *", Enabled: true}}}
	jobs, err := main.DataAPIJobs(context.Background(), newJobsClient(t, fake), "shop-data")
	if err != nil || len(jobs) != 1 || jobs[0].AlertRuleID != "" {
		t.Fatalf("a plan without alert rules: %+v %v", jobs, err)
	}
}

// A failed run exits 1 with --json too: scripts and agents read the exit
// code, and the JSON outcome alone left a failed job looking successful.
func TestDataAPICronRunFailedExitsOneInBothModes(t *testing.T) {
	for _, args := range [][]string{
		{"data-api", "cron", "run", "shop-data", "cleanup", "--wait", "1s"},
		{"--json", "data-api", "cron", "run", "shop-data", "cleanup", "--wait", "1s"},
	} {
		fake := &jobsAPI{crons: []api.CronResponse{
			{ID: "cron-9", Path: "/__gregale/jobs/cleanup?call=api.delete_expired", Schedule: "0 3 * * *", Enabled: true},
		}}
		fake.secrets = map[string]string{"DATA_API_JOB_CLEANUP": `{"function":"api.delete_expired"}`}
		client := newJobsClient(t, fake)
		t.Setenv("FAAS_API", client.BaseURL())
		t.Setenv("FAAS_TOKEN", "test-token")
		stdout, stderr, restore := main.SwapIO(t)
		code := main.Run(args)
		restore()
		if code != 1 || !strings.Contains(stdout.String(), "failed") {
			t.Fatalf("%v: exit %d, stdout=%s stderr=%s", args, code, stdout.String(), stderr())
		}
	}
}
