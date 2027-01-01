package agentd_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// browserRunStore ends every action at once with the output its kind has.
type browserRunStore struct {
	outputs  map[string]string
	failing  map[string]bool
	codes    map[string]int
	kinds    []string
	args     []agentstore.SandboxActionArgs
	results  []agentstore.SandboxDesktopRunResult
	done     bool
	waiting  string
	resumed  bool
	failCode string
}

func (f *browserRunStore) SandboxDesktopRunsToAct(context.Context, []string) ([]agentstore.ActingSandboxDesktopRun, error) {
	return nil, errors.New("not used")
}

func (f *browserRunStore) CloseSessionsOfEndedOneCallRuns(context.Context, []string) (int, error) {
	return 0, errors.New("not used")
}

func (f *browserRunStore) SaveSandboxDesktopRunResults(_ context.Context, _ agentstore.ActingSandboxDesktopRun,
	results []agentstore.SandboxDesktopRunResult, done bool) (bool, error) {
	f.results, f.done = slices.Clone(results), done
	return true, nil
}

func (f *browserRunStore) WaitSandboxDesktopRun(_ context.Context, _ agentstore.ActingSandboxDesktopRun, reason string) (bool, error) {
	f.waiting = reason
	return true, nil
}

func (f *browserRunStore) ResumeSandboxDesktopRun(context.Context, agentstore.ActingSandboxDesktopRun) (bool, error) {
	f.resumed = true
	return true, nil
}

func (f *browserRunStore) FailActingSandboxDesktopRun(_ context.Context, _, code, _ string) (bool, error) {
	f.failCode = code
	return true, nil
}

func (f *browserRunStore) CreateSandboxAPIAction(_ context.Context, _, _, kind string, args agentstore.SandboxActionArgs, _ string,
	_ int) (agentstore.SandboxAction, bool, error) {
	f.kinds, f.args = append(f.kinds, kind), append(f.args, args)
	return agentstore.SandboxAction{Seq: len(f.kinds)}, false, nil
}

func (f *browserRunStore) SandboxActionResult(_ context.Context, _, _ string, seq int) (agentstore.SandboxActionResult, error) {
	kind, code := f.kinds[seq-1], 0
	if f.failing[kind] {
		code = 1
	}
	if c, ok := f.codes[kind]; ok {
		code = c
	}
	return agentstore.SandboxActionResult{Kind: kind, State: agentstore.SandboxActionDone, ExitCode: &code, Output: []byte(f.outputs[kind])}, nil
}

func workBrowserRun(store *browserRunStore, r agentstore.ActingSandboxDesktopRun) {
	workBrowserRunOn(store, r, agentstore.SessionDevice{})
}

func workBrowserRunOn(store *browserRunStore, r agentstore.ActingSandboxDesktopRun, device agentstore.SessionDevice) {
	s := agentd.New(nil, nil, agentd.Config{}, nil).NewSandboxes(nil, nil, agentd.SandboxConfig{BrowserRuns: true})
	agentd.WorkBrowserRun(context.Background(), s, store, agentstore.SandboxClaim{ID: "sbx", AccountID: "acct", Plan: string(api.PlanPro),
		Browser: true, Network: api.SandboxNetworkWeb, Device: device}, r)
}

func acting(content string) agentstore.ActingSandboxDesktopRun {
	return agentstore.ActingSandboxDesktopRun{ID: "run", SessionID: "sbx", State: api.SandboxDesktopRunActing, Steps: 1, MaxSteps: 5,
		Content: json.RawMessage(content)}
}

// adr: 20261223230500 §2 — a turn's tool calls run as browser actions in
// order, the model reads the page after each, and a call after one that
// failed is not run.
func TestBrowserRunActs(t *testing.T) {
	store := &browserRunStore{outputs: map[string]string{"navigate": `{"url":"https://example.com/","title":"Shop","text":"Price $5"}`,
		"click": "ref 9 is not on the page"}, failing: map[string]bool{"click": true}}
	workBrowserRun(store, acting(`[{"type":"tool_use","id":"t1","name":"navigate","input":{"url":"https://example.com/"}}]`))
	if r := store.results; !slices.Equal(store.kinds, []string{"navigate"}) || !store.done || r[0].IsError || !strings.Contains(r[0].Text, "Price $5") {
		t.Fatalf("ran %q, results %+v", store.kinds, store.results)
	}
	workBrowserRun(store, acting(`[{"type":"tool_use","id":"t2","name":"click","input":{"ref":9}},{"type":"tool_use","id":"t3","name":"back","input":{}}]`))
	if r := store.results; !slices.Equal(store.kinds, []string{"navigate", "click"}) || len(r) != 2 || !r[0].IsError ||
		!strings.Contains(r[0].Text, "ref 9") || !r[1].IsError {
		t.Fatalf("after a failed click ran %q, results %+v", store.kinds, store.results)
	}

	// The first call numbers the page's controls again, so a later ref may
	// name another control: it is refused, not clicked.
	stale := &browserRunStore{outputs: store.outputs}
	workBrowserRun(stale, acting(`[{"type":"tool_use","id":"t1","name":"navigate","input":{"url":"https://example.com/"}},
		{"type":"tool_use","id":"t2","name":"click","input":{"ref":7}}]`))
	if r := stale.results; !slices.Equal(stale.kinds, []string{"navigate"}) || len(r) != 2 || !r[1].IsError || !strings.Contains(r[1].Text, "latest page") {
		t.Fatalf("a stale ref ran %q: %+v", stale.kinds, stale.results)
	}
	dialog := &browserRunStore{outputs: map[string]string{"click": `{"url":"https://example.com/"}`}}
	workBrowserRun(dialog, acting(`[{"type":"tool_use","id":"t1","name":"click","input":{"ref":1,"dialog":"accept","dialog_text":""}}]`))
	if len(dialog.args) != 1 || dialog.args[0].Dialog == nil || !dialog.args[0].Dialog.Accept || dialog.results[0].IsError {
		t.Fatalf("a click that accepts its dialog ran %+v: %+v", dialog.args, dialog.results)
	}

	private := &browserRunStore{}
	workBrowserRun(private, acting(`[{"type":"tool_use","id":"t1","name":"navigate","input":{"url":"http://169.254.169.254/"}}]`))
	if len(private.kinds) != 0 || !private.done || !private.results[0].IsError {
		t.Fatalf("a private address ran %q: %+v", private.kinds, private.results)
	}
}

// adr: 20261223230500 §4 — the wait opens in the guest before the person is
// asked; a hand-back answers the call with the page, and a guest that
// cannot wait answers the model an error.
func TestBrowserRunAsksAPerson(t *testing.T) {
	const ask = `[{"type":"tool_use","id":"t1","name":"request_help","input":{"reason":"payment"}}]`
	store := &browserRunStore{outputs: map[string]string{api.SandboxBrowserActionHelpStatus: `{"pending":true,"controlled":false}`}}
	workBrowserRun(store, acting(ask))
	if !slices.Equal(store.kinds, []string{api.SandboxBrowserActionHelpStatus, api.SandboxBrowserActionRequestHelp}) ||
		store.args[0].Text != api.SandboxBrowserHelpArm || store.args[1].Text != "payment" || store.waiting != "payment" || store.done {
		t.Fatalf("asked with %q %+v, waiting %q", store.kinds, store.args, store.waiting)
	}

	// A person who already has control is waited for, not asked again.
	held := &browserRunStore{outputs: map[string]string{api.SandboxBrowserActionHelpStatus: `{"pending":true,"controlled":true}`},
		codes: map[string]int{api.SandboxBrowserActionRequestHelp: 75}}
	workBrowserRun(held, acting(ask))
	if held.waiting != "payment" || held.done {
		t.Fatalf("a person in control: waiting %q, %+v", held.waiting, held.results)
	}

	old := &browserRunStore{failing: map[string]bool{api.SandboxBrowserActionHelpStatus: true}}
	workBrowserRun(old, acting(ask))
	if old.waiting != "" || !old.done || !old.results[0].IsError {
		t.Fatalf("a guest without help_status: waiting %q, %+v", old.waiting, old.results)
	}

	asked := time.Now().Add(-time.Minute)
	waiting := acting(ask)
	waiting.State, waiting.HelpAskedAt = api.SandboxDesktopRunWaitingForPerson, &asked
	still := &browserRunStore{outputs: store.outputs}
	workBrowserRun(still, waiting)
	if still.resumed || still.failCode != "" || len(still.results) != 0 {
		t.Fatalf("a run nobody helped yet moved on: %+v", still)
	}
	back := &browserRunStore{outputs: map[string]string{api.SandboxBrowserActionHelpStatus: `{"pending":false,"controlled":false,"ended":"handed_back"}`,
		"snapshot": `{"url":"https://example.com/paid","title":"Paid","text":"Thank you"}`}}
	workBrowserRun(back, waiting)
	if !back.resumed || !back.done || len(back.results) != 1 || !strings.Contains(back.results[0].Text, "handed the browser back") ||
		!strings.Contains(back.results[0].Text, "Thank you") {
		t.Fatalf("after the hand-back: %+v", back)
	}
	gone := &browserRunStore{outputs: map[string]string{api.SandboxBrowserActionHelpStatus: `{"pending":false,"controlled":false,"ended":"expired"}`}}
	workBrowserRun(gone, waiting)
	if gone.resumed || gone.failCode != api.CodeSandboxDesktopRunHelpExpired {
		t.Fatalf("an expired wait: %+v", gone)
	}
}

// adr: 20261223230500 §2 — in the screenshots view the computer tools act
// on the page's viewport: points come from the screenshot the model sees,
// and each answer says what the viewport does not show.
func TestBrowserRunScreenshotsView(t *testing.T) {
	store := &browserRunStore{outputs: map[string]string{}}
	for _, kind := range []string{"desktop_click", "desktop_type", "desktop_key", "snapshot", "navigate"} {
		store.outputs[kind] = `{"url":"https://example.com/cart","title":"Cart","text":"Total $5","elements":[{"ref":1}],"dialogs":[{"type":"confirm"}]}`
	}
	run := acting(`[{"type":"tool_use","id":"t1","name":"navigate","input":{"url":"https://example.com/"}},
		{"type":"tool_use","id":"t2","name":"left_click","toolset_name":"computer","input":{"coordinate":[640,400]}},
		{"type":"tool_use","id":"t3","name":"type","toolset_name":"computer","input":{"text":"two"}},
		{"type":"tool_use","id":"t4","name":"key","toolset_name":"computer","input":{"text":"Return"}},
		{"type":"tool_use","id":"t5","name":"click_dialog","input":{"x":10,"y":20,"accept":true,"text":"yes"}},
		{"type":"tool_use","id":"t6","name":"screenshot","toolset_name":"computer","input":{}}]`)
	run.View = api.SandboxBrowserRunViewScreenshots
	device := agentstore.SessionDevice{Viewport: &api.SandboxViewport{Width: 1920, Height: 1200, Scale: 1}}
	workBrowserRunOn(store, run, device)
	if !store.done || !slices.Equal(store.kinds, []string{"navigate", "desktop_click", "desktop_type", "desktop_key", "desktop_click", "snapshot"}) {
		t.Fatalf("ran %q: %+v", store.kinds, store.results)
	}
	if a := store.args[1]; a.X == nil || *a.X != 960 || *a.Y != 600 {
		t.Errorf("a click in the middle of the 1280x800 screenshot of a 1920x1200 page went to %+v", a)
	}
	if a := store.args[4]; *a.X != 15 || *a.Y != 30 || a.Dialog == nil || !a.Dialog.Accept || a.Dialog.Text != "yes" {
		t.Errorf("click_dialog ran %+v", a)
	}
	if !store.args[0].Screenshot || store.args[1].Screenshot || !store.args[5].Screenshot {
		t.Errorf("screenshots were taken by %+v", store.args)
	}
	for _, r := range store.results {
		if r.IsError || !strings.Contains(r.Text, "https://example.com/cart") || !strings.Contains(r.Text, "Dialogs answered") || strings.Contains(r.Text, "Total") {
			t.Errorf("%s answered %+v", r.Member, r)
		}
	}

	off := &browserRunStore{}
	run.Content = json.RawMessage(`[{"type":"tool_use","id":"t1","name":"left_click","toolset_name":"computer","input":{"coordinate":[1280,10]}}]`)
	workBrowserRunOn(off, run, agentstore.SessionDevice{})
	if len(off.kinds) != 0 || !off.results[0].IsError || !strings.Contains(off.results[0].Text, "1280x800") {
		t.Fatalf("a point off the page ran %q: %+v", off.kinds, off.results)
	}
}

// adr: 20261223230500 §3 — type_secret is recorded with the credential's
// name, on a ref or on the focused field, and one no action takes is
// refused before it is recorded.
func TestBrowserRunTypesACredential(t *testing.T) {
	page := map[string]string{api.SandboxBrowserActionTypeSecret: `{"url":"https://login.example.com/","title":"Sign in"}`}
	for _, tc := range []struct {
		view, input, selector string
		ref                   int
	}{
		{api.SandboxBrowserRunViewText, `{"ref":3,"name":"shop","submit":true}`, "", 3},
		{api.SandboxBrowserRunViewScreenshots, `{"name":"shop","submit":true}`, ":focus", 0},
	} {
		store := &browserRunStore{outputs: page}
		run := acting(`[{"type":"tool_use","id":"t1","name":"type_secret","input":` + tc.input + `}]`)
		run.View = tc.view
		workBrowserRun(store, run)
		if !slices.Equal(store.kinds, []string{api.SandboxBrowserActionTypeSecret}) || !store.done || store.results[0].IsError {
			t.Fatalf("%s ran %q: %+v", tc.view, store.kinds, store.results)
		}
		if a := store.args[0]; a.Text != "shop" || a.Ref != tc.ref || a.Selector != tc.selector || !a.Submit {
			t.Errorf("%s recorded %+v", tc.view, a)
		}
	}
	// The text view names its field: without a ref it types nowhere.
	for _, input := range []string{`{"ref":3,"name":"","submit":false}`, `{"name":"shop","submit":true}`} {
		bad := &browserRunStore{}
		run := acting(`[{"type":"tool_use","id":"t1","name":"type_secret","input":` + input + `}]`)
		run.View = api.SandboxBrowserRunViewText
		workBrowserRun(bad, run)
		if len(bad.kinds) != 0 || !bad.results[0].IsError {
			t.Errorf("type_secret %s ran %q: %+v", input, bad.kinds, bad.results)
		}
	}
}

// adr: 20261223230500 amendment 2026-12-31 — the text view drags between two
// points of its screenshot and reads the page after it; a point off the page
// or a missing one runs nothing.
func TestBrowserRunTextViewDrags(t *testing.T) {
	store := &browserRunStore{outputs: map[string]string{"desktop_drag": `{"url":"https://example.com/","text":"Box B is first","elements":[{"ref":1}]}`}}
	run := acting(`[{"type":"tool_use","id":"t1","name":"drag","input":{"x":100,"y":200,"to_x":640,"to_y":400}}]`)
	workBrowserRunOn(store, run, agentstore.SessionDevice{Viewport: &api.SandboxViewport{Width: 1920, Height: 1200, Scale: 1}})
	if !slices.Equal(store.kinds, []string{"desktop_drag"}) {
		t.Fatalf("ran %q: %+v", store.kinds, store.results)
	}
	if a := store.args[0]; *a.X != 150 || *a.Y != 300 || *a.ToX != 960 || *a.ToY != 600 {
		t.Errorf("dragged from %d,%d to %d,%d, want 150,300 to 960,600", *a.X, *a.Y, *a.ToX, *a.ToY)
	}
	if r := store.results[0]; r.IsError || !strings.Contains(r.Text, "Box B is first") || !strings.Contains(r.Text, "Controls:") {
		t.Errorf("answered %+v", r)
	}
	for _, input := range []string{`{"x":100,"y":200,"to_x":1280,"to_y":400}`, `{"x":100,"y":200,"to_x":640}`} {
		bad := &browserRunStore{}
		run.Content = json.RawMessage(`[{"type":"tool_use","id":"t1","name":"drag","input":` + input + `}]`)
		workBrowserRun(bad, run)
		if len(bad.kinds) != 0 || len(bad.results) != 1 || !bad.results[0].IsError {
			t.Errorf("%s ran %q: %+v", input, bad.kinds, bad.results)
		}
	}
}
