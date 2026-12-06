// adr: 20261117065818 §3 — a gregale_browser session is admitted like a
// browser session on web egress, under the same switches and plan limits,
// with the plan's browser idle close and lifetime, once per call, exposing
// no port; an action is read back in full.
package sandboxes_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func (f *fakeStore) CreateBrowserSession(ctx context.Context, a agentstore.SandboxAdmission, args agentstore.SandboxActionArgs,
	call agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, error) {
	f.mu.Lock()
	f.openArgs = args
	f.mu.Unlock()
	return f.CreateSandboxTask(ctx, a, call)
}

func (f *fakeStore) BrowserSessionThread(_ context.Context, _, id string) (agentstore.SandboxThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if th, ok := f.threads[id]; ok {
		return th, nil
	}
	return agentstore.SandboxThread{}, agentstore.ErrNotFound
}

func (f *fakeStore) CreateSandboxAction(context.Context, string, string, string, agentstore.SandboxActionArgs,
	agentstore.SandboxTaskCall) (agentstore.SandboxAction, bool, error) {
	return agentstore.SandboxAction{}, false, nil
}

func (f *fakeStore) SandboxActionResult(_ context.Context, _, id string, seq int) (agentstore.SandboxActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	res, ok := f.actionResults[fmt.Sprintf("%s/%d", id, seq)]
	if !ok {
		return res, agentstore.ErrNotFound
	}
	return res, nil
}

func TestAdmitBrowserSession(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	call := agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: "call_1", IssuedAt: f.now}
	ctx := context.Background()
	if _, _, p := f.h.AdmitBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000}, call); p == nil || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("with the switches off = %+v", p)
	}
	f.h.Browser, f.h.WebNetwork = true, true
	for name, acct := range map[string]state.Account{"a plan without it": {ID: account, Plan: api.PlanFree}} {
		if _, _, p := f.h.AdmitBrowserSession(ctx, acct, agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000}, call); p == nil || p.Status >= 500 {
			t.Errorf("%s: admitted, or %+v", name, p)
		}
	}
	if _, _, p := f.h.AdmitBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "http://10.0.0.1/", MaxChars: 4000}, call); p == nil || p.Status >= 500 {
		t.Fatalf("a private host: %+v", p)
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("a refused open created %d sessions", len(f.store.sessions))
	}
	sb, existing, p := f.h.AdmitBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000}, call)
	a := f.store.admitted
	idx := api.PlanPro.PlanIndex()
	if p != nil || existing || !a.Browser || a.NetworkMode != api.SandboxNetworkWeb || len(a.Ports) != 0 || a.Task != nil ||
		a.IdleTimeoutSec != api.SandboxBrowserIdleCloseSec[idx] || !reflect.DeepEqual(f.store.openArgs, agentstore.SandboxActionArgs{URL: "https://example.com/", MaxChars: 4000}) {
		t.Fatalf("admitted %+v, %v, %+v, args %+v", a, existing, p, f.store.openArgs)
	}
	if want := f.now.Add(time.Duration(api.SandboxMaxLifetimeSec[idx]) * time.Second); !a.ExpiresAt.Equal(want) {
		t.Fatalf("expires at %v, want %v", a.ExpiresAt, want)
	}
	again, existing, p := f.h.AdmitBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000}, call)
	if p != nil || !existing || again.ID != sb.ID || len(f.store.sessions) != 1 {
		t.Fatalf("a retried open: %+v, %v, %+v, %d sessions", again, existing, p, len(f.store.sessions))
	}
}

// ADR-20261203195815 §4: an open may cap its session's lifetime and actions
// below the plan's, never above.
func TestAdmitBrowserSessionCaps(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	f.h.Browser, f.h.WebNetwork = true, true
	ctx := context.Background()
	idx := api.PlanPro.PlanIndex()
	call := func(id string) agentstore.SandboxTaskCall {
		return agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: id, IssuedAt: f.now}
	}
	for name, open := range map[string]agentstore.BrowserOpen{
		"a lifetime past the plan's": {LifetimeS: api.SandboxMaxLifetimeSec[idx] + 1},
		"actions past the plan's":    {MaxActions: api.SandboxBrowserActionsMax[idx] + 1},
	} {
		open.URL, open.MaxChars = "https://example.com/", 4000
		if _, _, p := f.h.AdmitBrowserSession(ctx, pro(), open, call(name)); p == nil || p.Code != api.CodeAgentLimit {
			t.Errorf("%s: %+v", name, p)
		}
	}
	_, _, p := f.h.AdmitBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000,
		LifetimeS: 120, MaxActions: 25}, call("ok"))
	a := f.store.admitted
	if p != nil || a.MaxActions != 25 || !a.ExpiresAt.Equal(f.now.Add(120*time.Second)) {
		t.Fatalf("admitted %+v, %+v", a, p)
	}
}

func TestActionResultView(t *testing.T) {
	zero, one := 0, 1
	ok := sandboxes.ActionResultView("sbx", 2, agentstore.SandboxActionResult{Kind: "click", Args: agentstore.SandboxActionArgs{Ref: 4},
		State: "done", ExitCode: &zero, Output: []byte(`{"title":"E"}`)})
	if ok.SandboxID != "sbx" || ok.Seq != 2 || ok.Ref != 4 || string(ok.Result) != `{"title":"E"}` || ok.Output != "" {
		t.Fatalf("a snapshot = %+v", ok)
	}
	failed := sandboxes.ActionResultView("sbx", 3, agentstore.SandboxActionResult{Kind: "click", State: "done", ExitCode: &one,
		Output: []byte("ref 9 is not on the page\n")})
	if failed.Result != nil || failed.Output != "ref 9 is not on the page\n" {
		t.Fatalf("a failed click = %+v", failed)
	}
	pending := sandboxes.ActionResultView("sbx", 4, agentstore.SandboxActionResult{Kind: "back", State: "pending"})
	if pending.State != "pending" || pending.Result != nil || pending.Output != "" || pending.ExitCode != nil {
		t.Fatalf("a pending action = %+v", pending)
	}
}

// adr: 20261117065818 §5 — a kept screenshot is served as a JPEG to the
// account; an action without one, or past its retention, is 404.
func TestActionScreenshot(t *testing.T) {
	f := newFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	image := []byte("\xff\xd8\xff\xe0 jpeg")
	key := "sandbox-screenshots/a/s/x.jpg"
	if err := files.Put(context.Background(), key, bytes.NewReader(image)); err != nil {
		t.Fatal(err)
	}
	f.store.actionResults = map[string]agentstore.SandboxActionResult{
		"sbx/2": {Kind: "snapshot", State: "done", Screenshot: agentstore.SandboxScreenshot{Key: key, Bytes: int64(len(image))}},
		"sbx/3": {Kind: "click", State: "done"},
	}
	get := func(seq string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/actions/"+seq+"/screenshot", nil)
		r.SetPathValue("id", "sbx")
		r.SetPathValue("seq", seq)
		w := httptest.NewRecorder()
		f.h.ActionScreenshot(w, r, pro())
		return w
	}
	if w := get("2"); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), image) || w.Header().Get("Content-Type") != "image/jpeg" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("a kept screenshot = %d %q %v", w.Code, w.Body.Bytes(), w.Header())
	}
	for _, seq := range []string{"3", "4", "0", "x"} {
		if w := get(seq); w.Code != http.StatusNotFound && w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
			t.Errorf("seq %s = %d", seq, w.Code)
		}
	}
}

// adr: 20261124075005 amendment 17 — ?fit=WxH serves a larger screenshot
// scaled down to fit that box, and one that fits as it was kept.
func TestActionScreenshotFit(t *testing.T) {
	f := newFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	var shot bytes.Buffer
	if err := jpeg.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 1920, 1080)), &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	key := "sandbox-screenshots/a/s/big.jpg"
	if err := files.Put(context.Background(), key, bytes.NewReader(shot.Bytes())); err != nil {
		t.Fatal(err)
	}
	f.store.actionResults = map[string]agentstore.SandboxActionResult{
		"sbx/2": {Kind: "desktop_click", State: "done", Screenshot: agentstore.SandboxScreenshot{Key: key, Bytes: int64(shot.Len())}},
	}
	get := func(fit string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/actions/2/screenshot?fit="+fit, nil)
		r.SetPathValue("id", "sbx")
		r.SetPathValue("seq", "2")
		w := httptest.NewRecorder()
		f.h.ActionScreenshot(w, r, pro())
		return w
	}
	for fit, want := range map[string]image.Point{"1280x720": {1280, 720}, "1280x800": {1280, 720}, "640x640": {640, 360}, "4000x4000": {1920, 1080}} {
		w := get(fit)
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if w.Code != http.StatusOK || err != nil || cfg.Width != want.X || cfg.Height != want.Y ||
			w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
			t.Errorf("fit %s = %d %v %dx%d, length %s of %d", fit, w.Code, err, cfg.Width, cfg.Height, w.Header().Get("Content-Length"), w.Body.Len())
		}
	}
	if w := get("4000x4000"); !bytes.Equal(w.Body.Bytes(), shot.Bytes()) {
		t.Error("a screenshot that fits was re-encoded")
	}
	if w := get("wide"); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Errorf("an unreadable fit = %d", w.Code)
	}

	// adr: 20261124075005 amendment 19 — ?crop=X,Y,W,H serves that region in
	// the screenshot's own pixels, capped at 1280x800 or ?fit, never
	// enlarged; a region off the screenshot is refused.
	for q, want := range map[string]image.Point{
		"crop=100,50,400,300": {400, 300}, "crop=0,0,1920,1080": {1280, 720},
		"crop=1800,1000,120,80&fit=60x60": {60, 40},
	} {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/actions/2/screenshot?"+q, nil)
		r.SetPathValue("id", "sbx")
		r.SetPathValue("seq", "2")
		w := httptest.NewRecorder()
		f.h.ActionScreenshot(w, r, pro())
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(w.Body.Bytes()))
		if w.Code != http.StatusOK || err != nil || cfg.Width != want.X || cfg.Height != want.Y {
			t.Errorf("%s = %d %v %dx%d", q, w.Code, err, cfg.Width, cfg.Height)
		}
	}
	for _, q := range []string{"crop=1900,0,40,10", "crop=1,2,3", "crop=0,0,0,5", "crop=9223372036854775807,0,1,1"} {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/actions/2/screenshot?"+q, nil)
		r.SetPathValue("id", "sbx")
		r.SetPathValue("seq", "2")
		w := httptest.NewRecorder()
		f.h.ActionScreenshot(w, r, pro())
		if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", q, w.Code, w.Body.String())
		}
	}

	// A screenshot whose header claims more pixels than ?fit decodes is
	// refused before it is decoded; without fit it is served as kept.
	var huge bytes.Buffer
	if err := jpeg.Encode(&huge, image.NewGray(image.Rect(0, 0, 4000, 2100)), &jpeg.Options{Quality: 30}); err != nil {
		t.Fatal(err)
	}
	if err := files.Put(context.Background(), "sandbox-screenshots/a/s/huge.jpg", bytes.NewReader(huge.Bytes())); err != nil {
		t.Fatal(err)
	}
	f.store.actionResults["sbx/3"] = agentstore.SandboxActionResult{Kind: "screenshot", State: "done",
		Screenshot: agentstore.SandboxScreenshot{Key: "sandbox-screenshots/a/s/huge.jpg", Bytes: int64(huge.Len())}}
	for fit, want := range map[string]int{"?fit=1280x800": http.StatusUnprocessableEntity, "": http.StatusOK} {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/actions/3/screenshot"+fit, nil)
		r.SetPathValue("id", "sbx")
		r.SetPathValue("seq", "3")
		w := httptest.NewRecorder()
		f.h.ActionScreenshot(w, r, pro())
		if w.Code != want && !(want == http.StatusUnprocessableEntity && w.Code == http.StatusBadRequest) {
			t.Errorf("a huge screenshot %q = %d %s", fit, w.Code, w.Body.String())
		}
	}
}
