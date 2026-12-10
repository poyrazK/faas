package main_test

// adr: 20261208072512 §4 — `gregale sandbox browser pdf generate` sends the
// print options as a pdf action and downloads the copy Gregale kept;
// `screenshot capture` takes a snapshot with its screenshot, the whole page
// with --full-page, and downloads the JPEG.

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

type fakeBrowserPrintAPI struct {
	mu   sync.Mutex
	reqs []api.SandboxActionRequest
}

const fakePDF = "%PDF-1.7 fake"

func (f *fakeBrowserPrintAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		const base = "/v1/sandboxes/sbx-1/actions"
		switch {
		case r.Method == http.MethodPost && r.URL.Path == base:
			var req api.SandboxActionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxActionAccepted{SandboxID: "sbx-1", Seq: len(f.reqs), Kind: req.Kind, State: "pending"})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pdf"):
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte(fakePDF))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/screenshot"):
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpeg"))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, base+"/"):
			seq, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, base+"/"))
			req := f.reqs[seq-1]
			zero := 0
			res := api.SandboxActionResult{SandboxID: "sbx-1", Seq: seq, Kind: req.Kind, State: "done", ExitCode: &zero}
			if req.Kind == api.SandboxBrowserActionPDF {
				p := api.SandboxBrowserPDFDefaultPath
				if req.PDF != nil && req.PDF.Path != "" {
					p = req.PDF.Path
				}
				res.Result = json.RawMessage(`{"path":"` + p + `","bytes":` + strconv.Itoa(len(fakePDF)) + `}`)
				res.PDFURL = base + "/" + strconv.Itoa(seq) + "/pdf"
			} else {
				res.Result = json.RawMessage(`{"url":"https://e.com/","screenshot_bytes":4,"screenshot_clipped":true}`)
				res.ScreenshotURL = base + "/" + strconv.Itoa(seq) + "/screenshot"
			}
			_ = json.NewEncoder(w).Encode(res)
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

func TestSandboxBrowserPDF(t *testing.T) {
	f := &fakeBrowserPrintAPI{}
	f.serve(t)
	out := filepath.Join(t.TempDir(), "invoice.pdf")
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "pdf", "sbx-1", "--format", "A4", "--landscape", "--margin", "1cm,2cm",
		"--page-ranges", "1-2", "--scale", "1.5", "--path", "/workspace/out/invoice.pdf", "--output", out})
	restore()
	if code != 0 || len(f.reqs) != 1 {
		t.Fatalf("pdf = %d, %d actions:\n%s", code, len(f.reqs), stdout)
	}
	want := api.SandboxBrowserPDF{Path: "/workspace/out/invoice.pdf", Format: "A4", Landscape: true, Scale: 1.5, PageRanges: "1-2",
		Margin: &api.SandboxBrowserPDFMargin{Top: "1cm", Right: "2cm", Bottom: "1cm", Left: "2cm"}}
	if got := f.reqs[0]; got.Kind != api.SandboxBrowserActionPDF || got.PDF == nil || got.PDF.Margin == nil ||
		*got.PDF.Margin != *want.Margin || got.PDF.Format != want.Format || got.PDF.Path != want.Path || !got.PDF.Landscape ||
		got.PDF.Scale != want.Scale || got.PDF.PageRanges != want.PageRanges {
		t.Fatalf("sent %+v %+v", got, got.PDF)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != fakePDF {
		t.Fatalf("downloaded %q, %v", data, err)
	}
	if !strings.Contains(stdout.String(), "/workspace/out/invoice.pdf") {
		t.Fatalf("printed %q", stdout.String())
	}
	// Bad options are refused before any request.
	for _, args := range [][]string{{"--format", "B5"}, {"--margin", "1,2,3,4,5"}, {"--scale", "x"}, {"--path", "/etc/a.pdf"}} {
		if code := main.Run(append([]string{"sandbox-browser", "pdf", "sbx-1"}, args...)); code == 0 {
			t.Errorf("%v exited 0", args)
		}
	}
	if len(f.reqs) != 1 {
		t.Fatalf("refused runs sent %d actions", len(f.reqs)-1)
	}
}

func TestSandboxBrowserScreenshot(t *testing.T) {
	f := &fakeBrowserPrintAPI{}
	f.serve(t)
	out := filepath.Join(t.TempDir(), "page.jpg")
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "screenshot", "sbx-1", "--full-page", "--output", out})
	restore()
	if code != 0 || len(f.reqs) != 1 {
		t.Fatalf("screenshot = %d, %d actions:\n%s", code, len(f.reqs), stdout)
	}
	if got := f.reqs[0]; got.Kind != "snapshot" || !got.Screenshot || !got.FullPage {
		t.Fatalf("sent %+v", got)
	}
	if data, err := os.ReadFile(out); err != nil || string(data) != "jpeg" {
		t.Fatalf("saved %q, %v", data, err)
	}
}
