package main_test

// adr: 20261206083500 §5 — `gregale sandbox browser requests|logs|read|export`
// run one capture read each, send its fields, and print a line per entry,
// the body decoded, or the HAR file's path.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeCaptureAPI struct {
	mu   sync.Mutex
	reqs []api.SandboxActionRequest
	// pages, when set, answers network reads by their cursor and limit.
	pages func(api.SandboxBrowserCapture) string
}

func (f *fakeCaptureAPI) serve(t *testing.T) {
	t.Helper()
	results := map[string]string{
		"network": `{"entries":[{"seq":4,"state":"done","method":"GET","url":"https://e.com/api/x","type":"Fetch","status":500,"duration_ms":12,"started_at":"2026-12-06T10:00:00Z"},` +
			`{"seq":5,"state":"failed","method":"POST","url":"https://e.com/api/y","type":"XHR","error":"net::ERR_FAILED","started_at":"2026-12-06T10:00:01Z"}],"next_after":5,"dropped":0,"pending":0}`,
		"console":      `{"entries":[{"seq":2,"time":"2026-12-06T10:00:00Z","level":"error","source":"exception","text":"boom","url":"https://e.com/app.js","line":7}],"next_after":2,"dropped":0}`,
		"network_body": `{"entry":4,"mime_type":"application/octet-stream","encoding":"base64","body":"aGVsbG8="}`,
		"har":          `{"path":"/workspace/a.har","entries":2,"bytes":900}`,
		// ADR-20261206152828 §4: respond's snapshot reports the dialog it answered.
		"snapshot": `{"url":"https://e.com/","elements":[],"dialogs":[{"type":"prompt","message":"Name?","answer":"accepted","by":"action","tab":1}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/sbx-1/actions":
			var req api.SandboxActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxActionAccepted{SandboxID: "sbx-1", Seq: len(f.reqs), Kind: req.Kind, State: "pending"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/sandboxes/sbx-1/actions/"):
			seq, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/v1/sandboxes/sbx-1/actions/"))
			zero := 0
			req := f.reqs[seq-1]
			result := results[req.Kind]
			if f.pages != nil && req.Kind == "network" {
				result = f.pages(req.SandboxBrowserCapture)
			} else if (req.Kind == "network" || req.Kind == "console") && req.After > 0 {
				// The capture's end: nothing after the last entry.
				result = `{"entries":[],"next_after":` + strconv.FormatInt(req.After, 10) + `}`
			}
			_ = json.NewEncoder(w).Encode(api.SandboxActionResult{State: "done", ExitCode: &zero, Result: json.RawMessage(result)})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func TestSandboxBrowserCaptureReads(t *testing.T) {
	f := &fakeCaptureAPI{}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "requests", "sbx-1", "--errors", "--url-contains", "api/", "--limit", "20"})
	restore()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 0 || len(lines) != 2 || !strings.Contains(lines[0], "500") || !strings.Contains(lines[0], "https://e.com/api/x") ||
		!strings.Contains(lines[1], "ERR") || !strings.Contains(lines[1], "(net::ERR_FAILED)") {
		t.Fatalf("network exit %d, output:\n%s", code, out)
	}
	// Without --after the read pages to the capture's end at the largest
	// page, then prints the newest --limit.
	want := api.SandboxBrowserCapture{Limit: api.SandboxBrowserCaptureReadMax, URLContains: "api/", ErrorsOnly: true}
	if got := f.reqs[0]; got.Kind != "network" || got.SandboxBrowserCapture != want {
		t.Fatalf("network sent %+v", got)
	}
	if want.After = 5; f.reqs[1].SandboxBrowserCapture != want {
		t.Fatalf("network's second read sent %+v", f.reqs[1])
	}

	out, restore = main.CaptureStdout(t)
	code = main.Run([]string{"sandbox-browser", "logs", "sbx-1", "--level", "error"})
	restore()
	if code != 0 || !strings.Contains(out.String(), "exception") || !strings.Contains(out.String(), "boom  (https://e.com/app.js:7)") ||
		f.reqs[2].Level != "error" {
		t.Fatalf("console exit %d, sent %+v, output:\n%s", code, f.reqs[2], out)
	}

	file := filepath.Join(t.TempDir(), "body")
	if code := main.Run([]string{"sandbox-browser", "read", "sbx-1", "--entry", "4", "--output", file}); code != 0 || f.reqs[4].Entry != 4 {
		t.Fatalf("body exit %d, sent %+v", code, f.reqs[4])
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "hello" {
		t.Fatalf("body file %q, %v", data, err)
	}

	out, restore = main.CaptureStdout(t)
	code = main.Run([]string{"sandbox-browser", "export", "sbx-1", "--path", "/workspace/a.har"})
	restore()
	if code != 0 || strings.TrimSpace(out.String()) != "/workspace/a.har" || f.reqs[5].Path != "/workspace/a.har" {
		t.Fatalf("har exit %d, output:\n%s", code, out)
	}

	for _, args := range [][]string{
		{"sandbox-browser", "read", "sbx-1"},
		{"sandbox-browser", "export", "sbx-1", "--path", "/tmp/a.har"},
		{"sandbox-browser", "logs", "sbx-1", "--level", "loud"},
		{"sandbox-browser", "requests"},
	} {
		if code := main.Run(args); code == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	if len(f.reqs) != 6 {
		t.Fatalf("a refused command sent a read: %+v", f.reqs[6:])
	}
}

// adr: 20261206083500 amendment 1 — a network read lists a request again
// when it changes; --follow prints each request once, when it has ended.
func TestSandboxBrowserFollowPrintsARequestOnceItEnds(t *testing.T) {
	main.ResetJSONOut(t)
	printed := map[int64]bool{}
	out, restore := main.CaptureStdout(t)
	for _, page := range []string{
		`{"entries":[{"seq":1,"state":"pending","method":"GET","url":"https://e.com/a"},{"seq":2,"state":"done","status":200,"method":"GET","url":"https://e.com/b"}],"next_after":2}`,
		`{"entries":[{"seq":2,"state":"done","status":200,"method":"GET","url":"https://e.com/b"},{"seq":1,"state":"failed","error":"net::ERR_FAILED","method":"GET","url":"https://e.com/a"}],"next_after":4}`,
	} {
		if _, err := main.PrintCapturePage(json.RawMessage(page), "network", printed); err != nil {
			t.Fatal(err)
		}
	}
	restore()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "https://e.com/b") || !strings.Contains(lines[1], "net::ERR_FAILED") {
		t.Fatalf("follow printed:\n%s", out)
	}
}

// `requests` lists the newest entries: it pages to the capture's end, keeps
// each request's latest version, and halves its page when an agent-base
// that predates the stdout flush cut the answer short (an empty result).
// --after keeps the one page from that cursor.
func TestSandboxBrowserRequestsListsTheNewest(t *testing.T) {
	entry := func(seq int, state string) string {
		return `{"seq":` + strconv.Itoa(seq) + `,"state":"` + state + `","method":"GET","url":"https://e.com/` + strconv.Itoa(seq) + `"}`
	}
	f := &fakeCaptureAPI{pages: func(c api.SandboxBrowserCapture) string {
		switch {
		case c.Limit > 100:
			return "" // cut at 64 KiB by an older agent-base
		case c.After == 0:
			return `{"entries":[` + entry(1, "pending") + `,` + entry(2, "done") + `],"next_after":2}`
		case c.After == 2:
			return `{"entries":[` + entry(3, "done") + `,` + entry(1, "failed") + `],"next_after":4}`
		default:
			return `{"entries":[],"next_after":4}`
		}
	}}
	f.serve(t)
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "requests", "sbx-1", "--limit", "2"})
	restore()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 0 || len(lines) != 2 || !strings.Contains(lines[0], "https://e.com/3") || !strings.Contains(lines[1], "https://e.com/1") ||
		strings.Contains(out.String(), "https://e.com/2") {
		t.Fatalf("newest read exit %d, output:\n%s", code, out)
	}
	if f.reqs[0].Limit != api.SandboxBrowserCaptureReadMax || f.reqs[1].Limit >= f.reqs[0].Limit {
		t.Fatalf("an empty answer did not shrink the page: %+v", f.reqs[:2])
	}
	n := len(f.reqs)
	out, restore = main.CaptureStdout(t)
	code = main.Run([]string{"sandbox-browser", "requests", "sbx-1", "--after", "2", "--limit", "5"})
	restore()
	if code != 0 || len(f.reqs) != n+1 || f.reqs[n].After != 2 || !strings.Contains(out.String(), "https://e.com/3") {
		t.Fatalf("--after read exit %d, sent %+v, output:\n%s", code, f.reqs[n:], out)
	}
}
