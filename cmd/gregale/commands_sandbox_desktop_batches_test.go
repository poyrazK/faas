package main_test

// adr: 20261215080439 amendments 9 and 10 — `gregale sandbox desktop run
// --file`, `batches` and `schedules`.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const testRunSnapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"

// desktopBatchesAPI keeps the requests and the files of each upload.
type desktopBatchesAPI struct {
	got     []string
	uploads [][]string
}

func serveDesktopBatches(t *testing.T) *desktopBatchesAPI {
	t.Helper()
	f := &desktopBatchesAPI{}
	const run = `{"id":"run-1","sandbox_id":"sbx-1","state":"succeeded","answer":"done","files":[{"name":"out.csv","size":3,"sha256":"sha256:dc51b8c96c2d745df3bd5590d990230a482fd247123599548e0632fdbf97fc22","url":"/v1/sandboxes/sbx-1/runs/run-1/files/out.csv"}]}`
	answers := map[string]string{
		"GET /v1/desktop-run-batches/batch-1?limit=20": `{"id":"batch-1","state":"active","runs":{"succeeded":1,"waiting":1},"items":[` +
			`{"n":1,"inputs":{"file":"a"},"state":"succeeded","sandbox_id":"sbx-1","run_id":"run-1","answer":"first"},{"n":2,"inputs":{"file":"b"},"state":"waiting"}]}`,
		"POST /v1/desktop-runs":                               run,
		"GET /v1/sandboxes/sbx-1/runs/run-1":                  run,
		"GET /v1/sandboxes/sbx-1/runs/run-1/files/out.csv":    "ok\n",
		"POST /v1/desktop-run-batches?limit=1":                `{"id":"batch-1","state":"active","runs":{"waiting":2}}`,
		"PUT /v1/desktop-run-schedules/leads":                 `{"name":"leads","cron":"0 9 * * 1-5","timezone":"UTC","next_run_at":"2026-12-30T09:00:00Z"}`,
		"GET /v1/desktop-run-schedules":                       `{"schedules":[{"name":"leads","cron":"0 9 * * 1-5","timezone":"UTC"}]}`,
		"POST /v1/desktop-run-batches/batch-1/cancel?limit=1": `{"id":"batch-1","state":"finished","runs":{"cancelled":2}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/sandbox-snapshots/source" {
			f.uploads = append(f.uploads, tarNames(t, body))
			_, _ = w.Write([]byte(`{"id":"` + testRunSnapshot + `","bytes":` + strconv.Itoa(len(body)) + `,"sha256":"` + r.Header.Get(api.SandboxSourceSHA256Header) +
				`","expires_at":"2027-01-28T00:00:00Z"}`))
			return
		}
		req := r.Method + " " + r.URL.RequestURI()
		answer, ok := answers[req]
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
		} else if !ok {
			http.NotFound(w, r)
		} else {
			_, _ = w.Write([]byte(answer))
		}
		if r.URL.Path != "/v1/sandbox-snapshots/source/lookup" {
			f.got = append(f.got, req+" "+string(body))
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return f
}

func tarNames(t *testing.T, archive []byte) (names []string) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Error(err)
		return nil
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err != nil {
			return names
		}
		names = append(names, h.Name)
	}
}

// localRunFiles is a file and a directory with a link, which is not sent.
func localRunFiles(t *testing.T) (file, dir string) {
	t.Helper()
	root := t.TempDir()
	file, dir = filepath.Join(root, "orders.csv"), filepath.Join(root, "invoices")
	if err := os.MkdirAll(filepath.Join(dir, "q4"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, filepath.Join(dir, "a.pdf"), filepath.Join(dir, "q4", "b.pdf")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	return file, dir
}

func TestSandboxDesktopFilesBatchesAndSchedules(t *testing.T) {
	f := serveDesktopBatches(t)
	file, dir := localRunFiles(t)
	link := filepath.Join(t.TempDir(), "today.csv")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	run := []string{"--goal", "Enter {{file}}", "--integration", testBrowserRunIntegration, "--model", "m"}
	const named = `"snapshot_id":"` + testRunSnapshot + `","files":["orders.csv","invoices"]`
	for _, tc := range []struct {
		args       []string
		uploads    int
		sent, says []string
	}{
		{append([]string{"run", "--no-wait", "--file", file, "--file", dir + "/"}, run...), 1, []string{"POST /v1/desktop-runs ", named}, []string{"run-1"}},
		{append([]string{"batches", "create", "--inputs", `[{"file":"invoices/a.pdf"},{"file":"invoices/q4/b.pdf"}]`, "--file", file, "--file", dir}, run...), 1,
			[]string{"POST /v1/desktop-run-batches?limit=1 ", named, `"inputs":[{"file":"invoices/a.pdf"}`}, []string{"batch-1", "2 waiting"}},
		{[]string{"batches", "get", "batch-1"}, 0, []string{"GET /v1/desktop-run-batches/batch-1?limit=20 "}, []string{"first"}},
		{[]string{"batches", "download", "batch-1", "--output-dir", out}, 0, []string{"/files/out.csv"}, nil},
		{[]string{"batches", "cancel", "batch-1"}, 0, []string{"/v1/desktop-run-batches/batch-1/cancel"}, []string{"2 cancelled"}},
		{append([]string{"schedules", "set", "leads", "--cron", "0 9 * * 1-5", "--file", file}, run...), 1,
			[]string{"PUT /v1/desktop-run-schedules/leads ", `"files":["orders.csv"]`}, []string{"next 2026-12-30T09:00:00Z"}},
		{append([]string{"run", "--no-wait", "--file", link}, run...), 1, []string{`"files":["today.csv"]`}, []string{"run-1"}},
		{[]string{"schedules", "list"}, 0, []string{"GET /v1/desktop-run-schedules "}, []string{"leads"}},
		{[]string{"schedules", "rm", "leads"}, 0, []string{"DELETE /v1/desktop-run-schedules/leads "}, []string{"Deleted schedule leads"}},
	} {
		f.got, f.uploads = nil, nil
		stdout, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox-desktop"}, tc.args...))
		restore()
		sent := strings.Join(f.got, "\n")
		if code != 0 || len(f.uploads) != tc.uploads {
			t.Errorf("%v: exit %d, %d uploads, sent %s", tc.args, code, len(f.uploads), sent)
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
		if tc.uploads == 1 && strings.Contains(sent, `"invoices"]`) && !slices.Equal(f.uploads[0], []string{"invoices/a.pdf", "invoices/q4/b.pdf", "orders.csv"}) {
			t.Errorf("%v uploaded %v", tc.args, f.uploads[0])
		}
	}
	// Each run's files are under its number.
	if got, err := os.ReadFile(filepath.Join(out, "1", "out.csv")); err != nil || string(got) != "ok\n" {
		t.Errorf("download saved %q, %v", got, err)
	}
}

func TestSandboxDesktopBatchesRefuseBeforeSending(t *testing.T) {
	f := serveDesktopBatches(t)
	file, dir := localRunFiles(t)
	outputs := filepath.Join(dir, "outputs")
	if err := os.Mkdir(outputs, 0o755); err != nil {
		t.Fatal(err)
	}
	run := []string{"--goal", "Enter orders.csv", "--integration", testBrowserRunIntegration, "--model", "m"}
	for name, args := range map[string][]string{
		"a file for a session":      append([]string{"run", "sbx-1", "--file", file}, run...),
		"a file that is missing":    append([]string{"run", "--file", file + "x"}, run...),
		"two files of one name":     append([]string{"run", "--file", file, "--file", file}, run...),
		"the run's own folder":      append([]string{"run", "--file", outputs}, run...),
		"a batch without inputs":    append([]string{"batches", "create"}, run...),
		"a batch's inline password": append([]string{"batches", "create", "--inputs", `[{"a":"b"}]`, "--type-credential-value", "crm=HOME@crm.example.com"}, run...),
		"a schedule without a time": append([]string{"schedules", "set", "leads"}, run...),
		"a schedule every minute":   append([]string{"schedules", "set", "leads", "--cron", "* * * * *", "--file", file}, run...),
		"a bad schedule name":       append([]string{"schedules", "set", "My Leads", "--cron", "0 9 * * *", "--file", file}, run...),
	} {
		if code := main.Run(append([]string{"sandbox-desktop"}, args...)); code == 0 {
			t.Errorf("%s: exit 0", name)
		}
	}
	if len(f.got) != 0 || len(f.uploads) != 0 {
		t.Errorf("sent %v, uploaded %v", f.got, f.uploads)
	}
}
