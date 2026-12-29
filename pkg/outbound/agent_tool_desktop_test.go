package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

var testJPEG = []byte("\xff\xd8\xff\xe0 a screen")

// fakeShots answers every screenshot read the same way and keeps what it
// was asked.
type fakeShots struct {
	got     []api.AgentRunScreenshotRequest
	jpeg    []byte
	problem *api.Problem
	err     error
}

func (f *fakeShots) RunScreenshot(_ context.Context, req api.AgentRunScreenshotRequest) ([]byte, *api.Problem, error) {
	f.got = append(f.got, req)
	return f.jpeg, f.problem, f.err
}

func desktopTool(admit *fakeAdmitter, actions *fakeActions, shots *fakeShots) *AgentToolDesktop {
	return &AgentToolDesktop{On: true, Apid: admit, Actions: actions, Shots: shots, Poll: time.Millisecond}
}

// adr: 20261027090016 amendment 4 — the gateway's gregale_desktop waits
// for the run's action and returns what it left with the screen after it:
// the action's screenshot, read from apid under the run's lease and scaled
// as the call was.
func TestAgentToolDesktopReturnsTheScreen(t *testing.T) {
	admit := &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 4}}
	actions := &fakeActions{live: 2, end: agenttools.ActionEnd{SessionID: "sb-1", Kind: "desktop_click", Seq: 4, ExitCode: exit(0),
		ScaleFrom: "1920x1080", AskedScreenshot: true, ScreenshotBytes: 90_000}}
	shots := &fakeShots{jpeg: testJPEG}
	text, image, isError, err := desktopTool(admit, actions, shots).CallImage(context.Background(), browseTestRun,
		json.RawMessage(`{"action":"click","session_id":"sb-1","x":10,"y":20}`))
	if err != nil || isError {
		t.Fatalf("call = %q, %v, %v", text, isError, err)
	}
	if text != `{"session_id":"sb-1","action":"click","seq":4,"screen_width":1920,"screen_height":1080}` {
		t.Fatalf("text = %s", text)
	}
	if image == nil || image.MIMEType != "image/jpeg" || !bytes.Equal(image.Data, testJPEG) {
		t.Fatalf("image = %+v", image)
	}
	want := api.AgentRunScreenshotRequest{Run: api.AgentRunToolCaller{AccountID: "acct-1", RunID: "run-1", LeaseToken: browseTestLease,
		TenantID: "tenant-1", AgentID: browseTestRun.AgentID, AgentVersion: browseTestRun.AgentVersion}, SandboxID: "sb-1", Seq: 4, Fit: "1280x720"}
	if len(shots.got) != 1 || shots.got[0] != want {
		t.Fatalf("screenshot read = %+v", shots.got)
	}
	if len(admit.got) != 1 || admit.got[0].Tool != "gregale_desktop" || admit.got[0].Run.LeaseToken != browseTestLease {
		t.Fatalf("admitted %+v", admit.got)
	}
	if strings.Contains(text, browseTestLease) || strings.Contains(text, "_url") {
		t.Fatalf("the result carries what a run cannot use: %s", text)
	}
	// Call is the same answer without the picture.
	plain, isError, err := desktopTool(admit, actions, shots).Call(context.Background(), browseTestRun, json.RawMessage(`{"action":"screenshot","session_id":"sb-1"}`))
	if err != nil || isError || plain != text {
		t.Fatalf("Call = %q, %v, %v", plain, isError, err)
	}
}

func TestAgentToolDesktopResults(t *testing.T) {
	ended := func(end agenttools.ActionEnd) *fakeActions {
		end.SessionID = "sb-1"
		return &fakeActions{end: end}
	}
	for _, tc := range []struct {
		name      string
		admit     *fakeAdmitter
		actions   *fakeActions
		shots     *fakeShots
		wantText  string
		wantImage bool
		wantError bool
		wantReads int
	}{
		{name: "an action that asked for no screenshot reads none",
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 2}},
			actions:  ended(agenttools.ActionEnd{Kind: "desktop_windows", Seq: 2, ExitCode: exit(0), Output: []byte("0x1 Terminal\n")}),
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `{"session_id":"sb-1","action":"windows","seq":2,"output":"0x1 Terminal"}`},
		{name: "a screenshot that was not kept is said so",
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 1}},
			actions:  ended(agenttools.ActionEnd{Kind: "desktop_screenshot", Seq: 1, ExitCode: exit(0), AskedScreenshot: true}),
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `"screenshot_error":"the screenshot was not kept`},
		{name: "a screenshot apid cannot serve does not fail the action", wantReads: 1,
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 3}},
			actions:  ended(agenttools.ActionEnd{Kind: "desktop_type", Seq: 3, ExitCode: exit(0), AskedScreenshot: true, ScreenshotBytes: 10}),
			shots:    &fakeShots{err: errors.New("apid answered 500 for lease " + browseTestLease)},
			wantText: `"screenshot_error":"the screenshot could not be read"`},
		{name: "a screenshot past its retention", wantReads: 1,
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 3}},
			actions:  ended(agenttools.ActionEnd{Kind: "desktop_key", Seq: 3, ExitCode: exit(0), AskedScreenshot: true, ScreenshotBytes: 10}),
			shots:    &fakeShots{problem: api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Screenshot not found", "")},
			wantText: `"screenshot_error":"the screenshot was not kept, or is past its retention"`},
		{name: "an action that failed is the tool's error, with the screen it left", wantReads: 1, wantImage: true, wantError: true,
			admit: &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 5}},
			actions: ended(agenttools.ActionEnd{Kind: "desktop_launch", Seq: 5, ExitCode: exit(1), Output: []byte("gregale-desktop: no program gimp"),
				AskedScreenshot: true, ScreenshotBytes: 10}),
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `"error":"no program gimp"`},
		{name: "a session that ended under the action", wantError: true,
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 5}},
			actions:  ended(agenttools.ActionEnd{Kind: "desktop_click", Seq: 5, OutcomeCode: "run_ended", AskedScreenshot: true}),
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `the session ended before the action finished (run_ended)`},
		{name: "zoom is a region of a kept screenshot", wantReads: 1, wantImage: true,
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 4, Result: `{"action":"zoom","seq":4}`, Crop: "0,0,960,540"}},
			actions:  &fakeActions{},
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `{"action":"zoom","seq":4}`},
		{name: "a zoom whose screenshot is gone", wantReads: 1, wantError: true,
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", ActionSeq: 4, Result: `{"action":"zoom","seq":4}`, Crop: "0,0,960,540"}},
			actions:  &fakeActions{},
			shots:    &fakeShots{problem: api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Screenshot not found", "")},
			wantText: `gregale_desktop: the screenshot was not kept, or is past its retention; take a screenshot, then zoom`},
		{name: "close answers at once, with no picture",
			admit:    &fakeAdmitter{call: api.AgentRunToolCall{SandboxID: "sb-1", Result: `{"action":"close","closed":true}`}},
			actions:  &fakeActions{},
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `{"action":"close","closed":true}`},
		{name: "what apid refuses is the agent's to read", wantError: true,
			admit:    &fakeAdmitter{problem: api.ErrValidation("gregale_desktop: this run has no desktop session \"sb-9\"; open one")},
			actions:  &fakeActions{},
			shots:    &fakeShots{jpeg: testJPEG},
			wantText: `this run has no desktop session`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, image, isError, err := desktopTool(tc.admit, tc.actions, tc.shots).CallImage(context.Background(), browseTestRun,
				json.RawMessage(`{"action":"screenshot","session_id":"sb-1"}`))
			if err != nil || isError != tc.wantError || !strings.Contains(text, tc.wantText) || (image != nil) != tc.wantImage {
				t.Fatalf("call = %q, image %v, error %v, %v", text, image != nil, isError, err)
			}
			if len(tc.shots.got) != tc.wantReads {
				t.Fatalf("read %d screenshots, want %d", len(tc.shots.got), tc.wantReads)
			}
			if strings.Contains(text, browseTestLease) {
				t.Fatalf("the lease token leaked: %s", text)
			}
			if tc.admit.call.Crop != "" && (tc.shots.got[0].Crop != tc.admit.call.Crop || tc.shots.got[0].Seq != 4 || tc.shots.got[0].Fit != "") {
				t.Fatalf("zoom read %+v", tc.shots.got[0])
			}
		})
	}
}

func TestAgentToolDesktopIsOffUntilWired(t *testing.T) {
	var none *AgentToolDesktop
	for _, tool := range []*AgentToolDesktop{none, {}, {On: true}, {On: true, Apid: &fakeAdmitter{}, Actions: &fakeActions{}},
		{Apid: &fakeAdmitter{}, Actions: &fakeActions{}, Shots: &fakeShots{}}} {
		if tool.Enabled() {
			t.Fatalf("%+v is enabled", tool)
		}
	}
	tool := desktopTool(&fakeAdmitter{}, &fakeActions{}, &fakeShots{})
	if !tool.Enabled() || tool.Name() != api.AgentCapabilityDesktop || tool.Description() != agenttools.DesktopGateway().Description ||
		tool.CallTimeout(api.PlanPro) != time.Duration(api.SandboxTaskTimeoutSec[api.PlanPro.PlanIndex()]+api.AgentCapabilitySessionStartSec)*time.Second {
		t.Fatalf("the tool is not the catalog's: %s", tool.Name())
	}
}

// pictureTool is a gateway tool whose result carries a picture.
type pictureTool struct {
	fakeTool
	image *CapabilityImage
}

func (p *pictureTool) CallImage(ctx context.Context, run AgentRunIdentity, args json.RawMessage) (string, *CapabilityImage, bool, error) {
	text, isError, err := p.Call(ctx, run, args)
	return text, p.image, isError, err
}

// The gateway hands a tool's picture to the run as MCP image content
// beside the text, and leaves out one over AgentCapabilityImageMaxBytes.
func TestCapabilityGatewayReturnsAToolsPicture(t *testing.T) {
	for _, tc := range []struct {
		name  string
		image *CapabilityImage
		want  bool
	}{
		{"a picture", &CapabilityImage{MIMEType: "image/jpeg", Data: testJPEG}, true},
		{"no picture", nil, false},
		{"an empty picture", &CapabilityImage{MIMEType: "image/jpeg"}, false},
		{"a picture over the limit", &CapabilityImage{MIMEType: "image/jpeg", Data: make([]byte, api.AgentCapabilityImageMaxBytes+1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Plan: api.PlanPro, Policy: allow("web_fetch")}}
			tool := &pictureTool{fakeTool: fakeTool{name: "web_fetch", enabled: true}, image: tc.image}
			cs := connect(t, serveCapabilities(t, store, tool))
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: map[string]any{}})
			if err != nil || res.IsError || len(res.Content) == 0 {
				t.Fatalf("call = %+v, %v", res, err)
			}
			if text, ok := res.Content[0].(*mcp.TextContent); !ok || text.Text != "ran for "+capabilityTestRun.RunID {
				t.Fatalf("the text is not first: %+v", res.Content[0])
			}
			var got *mcp.ImageContent
			if len(res.Content) > 1 {
				got, _ = res.Content[1].(*mcp.ImageContent)
			}
			if (got != nil) != tc.want || len(res.Content) > 2 {
				t.Fatalf("content = %d parts, image %v, want image %v", len(res.Content), got != nil, tc.want)
			}
			if got != nil && (got.MIMEType != "image/jpeg" || !bytes.Equal(got.Data, testJPEG)) {
				t.Fatalf("image = %s %q", got.MIMEType, got.Data)
			}
		})
	}
}

// screenshotStub answers api.AgentRunScreenshotsPath with each answer in
// turn, the last one for every later request.
func screenshotStub(t *testing.T, answers ...func(http.ResponseWriter)) (*ApidAgentTools, *[]api.AgentRunScreenshotRequest) {
	t.Helper()
	var n atomic.Int32
	var got []api.AgentRunScreenshotRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != api.AgentRunScreenshotsPath {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		var req api.AgentRunScreenshotRequest
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("body: %v", err)
		}
		got = append(got, req)
		answers[min(int(n.Add(1)), len(answers))-1](w)
	}))
	t.Cleanup(srv.Close)
	client, err := NewApidAgentTools(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return client, &got
}

func jpegAnswer(body []byte) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(body)
	}
}

// The gateway reads a screenshot from apid over the route the run's lease
// authenticates; apid's refusals are final, and its faults are retried.
func TestApidAgentToolsReadsAScreenshot(t *testing.T) {
	req := api.AgentRunScreenshotRequest{Run: api.AgentRunToolCaller{AccountID: "acct-1", RunID: "run-1", LeaseToken: browseTestLease,
		AgentID: "agent-1", AgentVersion: 2}, SandboxID: "sb-1", Seq: 4, Fit: "1280x720"}
	client, got := screenshotStub(t, answer(http.StatusBadGateway, ""), jpegAnswer(testJPEG))
	shot, problem, err := client.RunScreenshot(context.Background(), req)
	if err != nil || problem != nil || !bytes.Equal(shot, testJPEG) {
		t.Fatalf("screenshot = %q, %+v, %v", shot, problem, err)
	}
	if len(*got) != 2 || (*got)[1] != req {
		t.Fatalf("apid was asked %+v", *got)
	}

	for _, tc := range []struct {
		name   string
		answer func(http.ResponseWriter)
		status int
	}{
		{"a run that is not running, or a session that is not its own", answer(http.StatusNotFound, "404 page not found"), http.StatusNotFound},
		{"a refusal", answer(http.StatusBadRequest, `{"title":"Validation failed","detail":"fit must be WIDTHxHEIGHT"}`), http.StatusBadRequest},
		{"a picture over the limit", jpegAnswer(make([]byte, api.AgentCapabilityImageMaxBytes+1)), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, got := screenshotStub(t, tc.answer)
			shot, problem, err := client.RunScreenshot(context.Background(), req)
			if err != nil || shot != nil || problem == nil || problem.Status != tc.status || len(*got) != 1 {
				t.Fatalf("screenshot = %d bytes, %+v, %v after %d requests", len(shot), problem, err, len(*got))
			}
		})
	}

	// An answer that is not a JPEG is apid's fault, and so is a 5xx that
	// lasts; neither error names the lease.
	for _, bad := range []func(http.ResponseWriter){answer(http.StatusOK, `{"sandbox_id":"sb-1"}`), answer(http.StatusInternalServerError, "")} {
		client, got := screenshotStub(t, bad)
		if shot, problem, err := client.RunScreenshot(context.Background(), req); err == nil || shot != nil || problem != nil ||
			len(*got) != apidAgentToolAttempts || strings.Contains(err.Error(), browseTestLease) {
			t.Fatalf("screenshot = %d bytes, %+v, %v after %d requests", len(shot), problem, err, len(*got))
		}
	}
}
