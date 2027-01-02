package main_test

// adr: 20261226090000, 20261226110000 — `gregale sandbox browser recipes`,
// `batches` and `schedules`, and run --recipe.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// serveBrowserBatches answers every browser run route and keeps the requests.
func serveBrowserBatches(t *testing.T) *[]string {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		req := r.Method + " " + r.URL.RequestURI()
		got = append(got, req+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		answer := map[string]string{
			"POST /v1/browser-runs":                                `{"id":"run-1","sandbox_id":"sbx-1","state":"queued","max_steps":40}`,
			"GET /v1/sandboxes/sbx-1/runs/run-1":                   `{"id":"run-1","sandbox_id":"sbx-1","state":"succeeded","answer":"$6","recipe":{"name":"price","revision":1,"steps":5,"state":"model_took_over","stopped_at_step":3,"reason":"control_missing"}}`,
			"POST /v1/browser-recipes":                             `{"name":"price","revision":1,"step_count":5,"inputs":["sku"]}`,
			"GET /v1/browser-recipes":                              `{"recipes":[{"name":"price","revision":1,"step_count":5,"inputs":["sku"]}]}`,
			"POST /v1/browser-run-batches?limit=1":                 `{"id":"batch-1","state":"active","runs":{"waiting":2}}`,
			"GET /v1/browser-run-batches/batch-1?limit=20":         `{"id":"batch-1","state":"finished","runs":{"succeeded":2},"items":[{"n":1,"inputs":{"sku":"41"},"state":"succeeded","answer":"first"}],"next_after":1}`,
			"GET /v1/browser-run-batches/batch-1?after=1&limit=20": `{"id":"batch-1","state":"finished","runs":{"succeeded":2,"goal_not_reached":1},"items":[{"n":2,"inputs":{"sku":"77"},"state":"succeeded","answer":"second","goal_reached":false,"goal_problem":"out of stock"}]}`,
			"PUT /v1/browser-run-schedules/morning":                `{"name":"morning","cron":"0 9 * * 1-5","timezone":"Europe/Istanbul","next_run_at":"2026-12-28T06:00:00Z"}`,
		}[strings.TrimSuffix(req, "?state=queued&wait=25")]
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if answer == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return &got
}

func TestSandboxBrowserRecipesBatchesAndSchedules(t *testing.T) {
	got := serveBrowserBatches(t)
	file := filepath.Join(t.TempDir(), "skus.json")
	if err := os.WriteFile(file, []byte(`[{"sku":"41"},{"sku":"77"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	page := []string{"https://shop.example.com/p/{{sku:path}}", "--goal", "Price of {{sku}}", "--integration", testBrowserRunIntegration, "--model", "m"}
	for _, tc := range []struct {
		args       []string
		sent, says []string
	}{
		{[]string{"run", "--recipe", "price", "--input", "sku=41", "--skip-answer", "--signed-requests"},
			[]string{"POST /v1/browser-runs ", `"recipe":"price","inputs":{"sku":"41"},"skip_answer":true`, `"signed_requests":true`}, []string{"$6"}},
		{[]string{"recipes", "save", "price", "sbx-1", "run-1", "--input", "sku=41", "--replace"},
			[]string{"POST /v1/browser-recipes ", `"inputs":{"sku":"41"},"replace":true`}, []string{"price", "5 steps", "inputs sku"}},
		{[]string{"recipes", "list"}, []string{"GET /v1/browser-recipes "}, []string{"price"}},
		{[]string{"recipes", "rm", "price"}, []string{"DELETE /v1/browser-recipes/price "}, []string{"Deleted recipe price"}},
		{append([]string{"batches", "create", "--inputs", "@" + file}, page...),
			[]string{"POST /v1/browser-run-batches?limit=1 ", `"start_url":"https://shop.example.com/p/{{sku:path}}"`, `"inputs":[{"sku":"41"},{"sku":"77"}]`}, []string{"batch-1", "2 waiting"}},
		{[]string{"batches", "get", "batch-1"}, []string{"GET /v1/browser-run-batches/batch-1?limit=20 ", "?after=1"}, []string{"first", "The goal was not reached: out of stock"}},
		{[]string{"schedules", "set", "morning", "--recipe", "price", "--input", "sku=41", "--cron", "0 9 * * 1-5", "--timezone", "Europe/Istanbul"},
			[]string{"PUT /v1/browser-run-schedules/morning ", `"cron":"0 9 * * 1-5","timezone":"Europe/Istanbul"`}, []string{"next 2026-12-28T06:00:00Z"}},
		{[]string{"schedules", "rm", "morning"}, []string{"DELETE /v1/browser-run-schedules/morning "}, []string{"Deleted schedule morning"}},
	} {
		*got = nil
		stdout, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox-browser"}, tc.args...))
		restore()
		sent := strings.Join(*got, "\n")
		if code != 0 {
			t.Errorf("%v: exit %d, sent %s", tc.args, code, sent)
		}
		for _, want := range tc.sent {
			if !strings.Contains(sent, want) {
				t.Errorf("%v sent %s; want %s", tc.args, sent, want)
			}
		}
		for _, want := range tc.says {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%v printed %s; want %s", tc.args, stdout, want)
			}
		}
	}
}

func TestSandboxBrowserBatchesRefuseBeforeSending(t *testing.T) {
	got := serveBrowserBatches(t)
	for name, args := range map[string][]string{
		"a recipe with a page":      {"run", "https://shop.example.com", "--recipe", "price"},
		"a recipe with a goal":      {"run", "--recipe", "price", "--goal", "another"},
		"an input twice":            {"run", "--recipe", "price", "--input", "sku=1", "--input", "sku=2"},
		"a batch without inputs":    {"batches", "create", "--recipe", "price"},
		"inputs that are no array":  {"batches", "create", "--recipe", "price", "--inputs", `{"sku":"41"}`},
		"a batch's inline password": {"batches", "create", "--recipe", "price", "--inputs", `[{"sku":"41"}]`, "--type-credential-value", "shop=HOME@shop.example.com"},
		"a schedule without a time": {"schedules", "set", "morning", "--recipe", "price"},
		"a schedule every minute":   {"schedules", "set", "morning", "--recipe", "price", "--cron", "* * * * *"},
		"a bad schedule name":       {"schedules", "set", "Morning Price", "--recipe", "price", "--cron", "0 9 * * *"},
	} {
		if code := main.Run(append([]string{"sandbox-browser"}, args...)); code == 0 {
			t.Errorf("%s: exit 0", name)
		}
	}
	if len(*got) != 0 {
		t.Errorf("sent %v", *got)
	}
}
