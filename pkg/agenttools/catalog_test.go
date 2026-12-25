package agenttools_test

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// everyOptions is every combination of the catalog's switches.
func everyOptions() []agenttools.Options {
	var out []agenttools.Options
	for bits := range 1 << 7 {
		on := func(i int) bool { return bits&(1<<i) != 0 }
		out = append(out, agenttools.Options{BrowserExtract: on(0), BrowserFormActions: on(1),
			Desktop: agenttools.DesktopOptions{Steps: on(2), Text: on(3), ChooseFile: on(4), Help: on(5), TypeSecret: on(6)}})
	}
	return out
}

// The classes and the sensitive tools are the ADR's (ADR-20261027090016
// amendment 4, "Tool classes" and "Security"). A new tool is added here
// with its class, which decides the doors that may list it.
func TestCatalogClasses(t *testing.T) {
	want := []struct {
		name      string
		class     agenttools.Class
		sensitive bool
	}{
		{agenttools.NameSleep, agenttools.ClassWait, false},
		{agenttools.NameRun, agenttools.ClassSpawn, false},
		{agenttools.NameGitHubSubscribe, agenttools.ClassWait, false},
		{agenttools.NameBrowse, agenttools.ClassCall, false},
		{agenttools.NameBrowser, agenttools.ClassCall, true},
		{agenttools.NameDesktop, agenttools.ClassCall, true},
		{agenttools.NameSandbox, agenttools.ClassCall, true},
		{agenttools.NamePipeline, agenttools.ClassSpawn, false},
		{agenttools.NameTask, agenttools.ClassSpawn, false},
	}
	for _, o := range everyOptions() {
		tools := agenttools.Catalog(o)
		if len(tools) != len(want) {
			t.Fatalf("the catalog has %d tools, want %d", len(tools), len(want))
		}
		for i, tool := range tools {
			if tool.Name != want[i].name || tool.Class != want[i].class || tool.Sensitive != want[i].sensitive {
				t.Errorf("tool %d with %+v = %s %s sensitive=%t, want %+v", i, o, tool.Name, tool.Class, tool.Sensitive, want[i])
			}
			if tool.Description == "" || tool.InputSchema["type"] != "object" {
				t.Errorf("%s with %+v has no description or no object schema", tool.Name, o)
			}
		}
	}
}

// A tool's Actions are its schema's action enum, whatever the switches: a
// door that renders one tool per action reads the same list the schema
// offers.
func TestCatalogActionsMatchTheSchema(t *testing.T) {
	withActions := []string{agenttools.NameBrowser, agenttools.NameDesktop, agenttools.NameSandbox}
	for _, o := range everyOptions() {
		for _, tool := range agenttools.Catalog(o) {
			props, _ := tool.InputSchema["properties"].(map[string]any)
			action, has := props["action"].(map[string]any)
			if has != slices.Contains(withActions, tool.Name) {
				t.Fatalf("%s: action argument = %t", tool.Name, has)
			}
			if !has {
				if tool.Actions != nil {
					t.Errorf("%s has no action argument but Actions %v", tool.Name, tool.Actions)
				}
				continue
			}
			enum, _ := action["enum"].([]string)
			if len(enum) == 0 || !slices.Equal(tool.Actions, enum) {
				t.Errorf("%s with %+v: Actions %v, schema %v", tool.Name, o, tool.Actions, enum)
			}
			if tool.Actions[0] != "open" || tool.Actions[len(tool.Actions)-1] != "close" {
				t.Errorf("%s with %+v: actions %v do not start with open and end with close", tool.Name, o, tool.Actions)
			}
		}
	}
}

// A switch that is off leaves its actions out, and one that is on lists
// them.
func TestCatalogSwitchesListTheirActions(t *testing.T) {
	actions := func(o agenttools.Options, name string) []string {
		for _, tool := range agenttools.Catalog(o) {
			if tool.Name == name {
				return tool.Actions
			}
		}
		t.Fatalf("no tool %s", name)
		return nil
	}
	cases := []struct {
		tool    string
		on      agenttools.Options
		actions []string
	}{
		{agenttools.NameBrowser, agenttools.Options{BrowserExtract: true}, []string{"extract"}},
		{agenttools.NameBrowser, agenttools.Options{BrowserFormActions: true}, []string{"drag", "check"}},
		{agenttools.NameDesktop, agenttools.Options{Desktop: agenttools.DesktopOptions{Steps: true}}, []string{"steps"}},
		{agenttools.NameDesktop, agenttools.Options{Desktop: agenttools.DesktopOptions{Text: true}}, []string{"find_text"}},
		{agenttools.NameDesktop, agenttools.Options{Desktop: agenttools.DesktopOptions{ChooseFile: true}}, []string{"choose_file"}},
		{agenttools.NameDesktop, agenttools.Options{Desktop: agenttools.DesktopOptions{Help: true}}, []string{"request_help"}},
		{agenttools.NameDesktop, agenttools.Options{Desktop: agenttools.DesktopOptions{TypeSecret: true}}, []string{"type_secret"}},
	}
	for _, c := range cases {
		off, on := actions(agenttools.Options{}, c.tool), actions(c.on, c.tool)
		for _, a := range c.actions {
			if slices.Contains(off, a) || !slices.Contains(on, a) {
				t.Errorf("%s %s: listed with the switch off = %t, on = %t", c.tool, a, slices.Contains(off, a), slices.Contains(on, a))
			}
		}
		if len(on) != len(off)+len(c.actions) {
			t.Errorf("%s with %+v adds %d actions, want %d", c.tool, c.on, len(on)-len(off), len(c.actions))
		}
	}
}

// Each call declares the catalog afresh: a door that edits its copy of a
// schema does not change what another door renders.
func TestCatalogIsDeclaredAfreshEachCall(t *testing.T) {
	for _, o := range everyOptions() {
		before, err := json.Marshal(agenttools.Catalog(o))
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range agenttools.Catalog(o) {
			props := tool.InputSchema["properties"].(map[string]any) //nolint:forcetypeassert // TestCatalogClasses checks the schema.
			for name := range props {
				delete(props, name)
			}
			tool.InputSchema["type"] = "edited"
			for i := range tool.Actions {
				tool.Actions[i] = "edited"
			}
		}
		after, err := json.Marshal(agenttools.Catalog(o))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("editing one catalog changed the next, with %+v", o)
		}
	}
}

// Every limit a tool names is declared in pkg/api, where limits live.
func TestCatalogLimitsAreDeclared(t *testing.T) {
	files, err := filepath.Glob("../api/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("pkg/api's files: %v, %v", files, err)
	}
	declared := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST && gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				for _, name := range spec.(*ast.ValueSpec).Names { //nolint:forcetypeassert // A const or var declaration's specs.
					declared[name.Name] = true
				}
			}
		}
	}
	for _, tool := range agenttools.Catalog(agenttools.Options{}) {
		if len(tool.Limits) == 0 {
			t.Errorf("%s names no limit", tool.Name)
		}
		for _, limit := range tool.Limits {
			if !declared[limit] {
				t.Errorf("%s names limit %s, which pkg/api does not declare", tool.Name, limit)
			}
		}
	}
}

// Only a call-class tool can have a gateway description: the gateway never
// lists a tool that waits or spawns (amendment 4, "Tool classes"). These
// are the tools the gateway offers today.
func TestCatalogGatewayDescriptions(t *testing.T) {
	var offered []string
	for _, tool := range agenttools.Catalog(agenttools.Options{BrowserExtract: true, BrowserFormActions: true}) {
		if tool.GatewayDescription == "" {
			continue
		}
		offered = append(offered, tool.Name)
		if tool.Class != agenttools.ClassCall {
			t.Errorf("%s is %s and has a gateway description", tool.Name, tool.Class)
		}
		for _, word := range []string{"wake", "result_url", "credential", "_url"} {
			if strings.Contains(tool.GatewayDescription, word) {
				t.Errorf("%s: the gateway description speaks of %q, which a run in a VM cannot use", tool.Name, word)
			}
		}
	}
	if !reflect.DeepEqual(offered, []string{agenttools.NameBrowse, agenttools.NameBrowser, agenttools.NameDesktop, agenttools.NameSandbox}) {
		t.Fatalf("the gateway is offered %v", offered)
	}
}

// The gateway's gregale_browser is the catalog's, less what a run cannot
// read: every argument it takes is the catalog's own, word for word.
func TestBrowserGatewayIsTheCatalogsLessWhatARunCannotRead(t *testing.T) {
	full, gateway := agenttools.Browser(agenttools.BrowserOptions{}), agenttools.BrowserGateway()
	if gateway.Name != full.Name || gateway.Description != full.GatewayDescription || gateway.Class != full.Class ||
		gateway.Sensitive != full.Sensitive {
		t.Fatalf("the gateway's tool is not the catalog's: %+v", gateway)
	}
	fullProps, _ := full.InputSchema["properties"].(map[string]any)
	props, _ := gateway.InputSchema["properties"].(map[string]any)
	for _, omitted := range agenttools.BrowserGatewayOmits {
		if _, ok := fullProps[omitted]; !ok {
			t.Errorf("%q is not an argument of the catalog's tool", omitted)
		}
		if _, ok := props[omitted]; ok {
			t.Errorf("the gateway still takes %q", omitted)
		}
	}
	if len(props) != len(fullProps)-len(agenttools.BrowserGatewayOmits) {
		t.Fatalf("the gateway takes %d arguments of the catalog's %d", len(props), len(fullProps))
	}
	for name, schema := range props {
		if name != "action" && !reflect.DeepEqual(schema, fullProps[name]) {
			t.Errorf("the gateway declares %q differently", name)
		}
	}
	want := slices.DeleteFunc(slices.Clone(full.Actions), func(a string) bool { return a == agenttools.BrowserGatewayOmitsAction })
	if !reflect.DeepEqual(gateway.Actions, want) || len(want) != len(full.Actions)-1 {
		t.Fatalf("the gateway's actions = %v, want %v", gateway.Actions, want)
	}
	if gateway.InputSchema["additionalProperties"] != false {
		t.Fatal("the gateway's schema takes arguments it does not declare")
	}
	// The catalog's own declaration is untouched by the gateway's.
	if again := agenttools.Browser(agenttools.BrowserOptions{}); !reflect.DeepEqual(again.InputSchema, full.InputSchema) ||
		!slices.Contains(again.Actions, agenttools.BrowserGatewayOmitsAction) {
		t.Fatal("declaring the gateway's tool changed the catalog's")
	}
}

// The gateway's gregale_sandbox is the catalog's, without credentials or
// the checkpoint actions, and with the exec timeout the gateway can wait
// for.
func TestSandboxGatewayIsTheCatalogsWithoutCredentials(t *testing.T) {
	full, gateway := agenttools.Sandbox(), agenttools.SandboxGateway()
	actions := slices.DeleteFunc(slices.Clone(full.Actions), func(a string) bool { return slices.Contains(agenttools.SandboxGatewayOmitsActions, a) })
	if gateway.Name != full.Name || gateway.Description != full.GatewayDescription || gateway.Class != full.Class ||
		gateway.Sensitive != full.Sensitive || !reflect.DeepEqual(gateway.Actions, actions) ||
		!reflect.DeepEqual(agenttools.SandboxGatewayOmitsActions, []string{"checkpoint", "list_checkpoints", "restore", "fork"}) {
		t.Fatalf("the gateway's tool is not the catalog's: %+v", gateway)
	}
	if strings.Contains(gateway.Description, "checkpoint") || strings.Contains(gateway.Description, "restore") {
		t.Fatalf("the gateway's description names an action it has not: %s", gateway.Description)
	}
	fullProps, _ := full.InputSchema["properties"].(map[string]any)
	props, _ := gateway.InputSchema["properties"].(map[string]any)
	omits := agenttools.SandboxGatewayOmits
	if len(props) != len(fullProps)-len(omits) || !reflect.DeepEqual(omits, []string{"credentials", "checkpoint_id", "before"}) {
		t.Fatalf("the gateway takes %d arguments of the catalog's %d, less %v", len(props), len(fullProps), omits)
	}
	for _, name := range omits {
		if _, ok := props[name]; ok {
			t.Errorf("the gateway takes %s", name)
		}
	}
	if action, _ := props["action"].(map[string]any); !reflect.DeepEqual(action["enum"], gateway.Actions) {
		t.Errorf("the gateway's action enum is %v", action["enum"])
	}
	for name, schema := range props {
		want, _ := fullProps[name].(map[string]any)
		got, _ := schema.(map[string]any)
		switch name {
		case "timeout_s", "action":
			continue
		case "session_id", "preset", "image", "template", "network", "ram_mb", "lifetime_s":
			// Without restore, these describe open alone.
			if desc, _ := got["description"].(string); strings.Contains(desc, "restore") || strings.Contains(desc, "checkpoint") {
				t.Errorf("the gateway's %s names a checkpoint action: %s", name, desc)
			}
			got, want = maps.Clone(got), maps.Clone(want)
			delete(got, "description")
			delete(want, "description")
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the gateway declares %q differently", name)
		}
	}
	timeout, _ := props["timeout_s"].(map[string]any)
	if timeout["maximum"] != api.AgentRunToolExecTimeoutSec[api.PlanScale.PlanIndex()] {
		t.Fatalf("timeout_s = %v", timeout)
	}
	if _, ok := agenttools.Sandbox().InputSchema["properties"].(map[string]any)["credentials"]; !ok {
		t.Fatal("declaring the gateway's tool changed the catalog's")
	}
	// An exec the gateway admits ends before the gateway's call does, and
	// is one the plan allows.
	for idx, exec := range api.AgentRunToolExecTimeoutSec {
		if exec > api.SandboxExecActionTimeoutSec[idx] || (exec == 0) != (api.SandboxTaskTimeoutSec[idx] == 0) ||
			exec != 0 && api.SandboxTaskTimeoutSec[idx]-exec < 15 {
			t.Errorf("plan %d: an exec of %d s against a call of %d s and a plan of %d s", idx, exec, api.SandboxTaskTimeoutSec[idx],
				api.SandboxExecActionTimeoutSec[idx])
		}
	}
}

// gregale_sandbox's result is read the same way behind every door.
func TestSandboxEnd(t *testing.T) {
	code := func(c int) *int { return &c }
	end := func(kind string, seq int, exit *int, output, outcome string) agenttools.ActionEnd {
		return agenttools.ActionEnd{SessionID: "sb", Kind: kind, Seq: seq, ExitCode: exit, Output: []byte(output), OutcomeCode: outcome}
	}
	tests := []struct {
		name string
		end  agenttools.ActionEnd
		want string
	}{
		{"open lists the workspace", end(api.SandboxExecActionFileList, 1, code(0), `{"entries":[{"path":"a"}],"truncated":true}`, ""),
			`{"session_id":"sb","action":"open","seq":1,"entries":[{"path":"a"}],"truncated":true}`},
		{"an exec that failed is a result", end(api.SandboxExecActionExec, 2, code(0), `{"exit_code":1,"wall_time_ms":12,"stdout":"","stderr":"no"}`, ""),
			`{"session_id":"sb","action":"exec","seq":2,"exit_code":1,"wall_time_ms":12,"stderr":"no"}`},
		{"an exec that passed keeps its zero", end(api.SandboxExecActionExec, 2, code(0), `{"exit_code":0,"wall_time_ms":3,"stdout":"ok\n","stderr":""}`, ""),
			`{"session_id":"sb","action":"exec","seq":2,"exit_code":0,"wall_time_ms":3,"stdout":"ok\n"}`},
		{"a file read", end(api.SandboxExecActionFileRead, 3, code(0), `{"path":"/workspace/a","bytes":2,"content":"hi","encoding":"utf8"}`, ""),
			`{"session_id":"sb","action":"read_file","seq":3,"path":"/workspace/a","bytes":2,"content":"hi","encoding":"utf8"}`},
		{"an empty file written", end(api.SandboxExecActionFileWrite, 4, code(0), `{"path":"/workspace/a","bytes":0}`, ""),
			`{"session_id":"sb","action":"write_file","seq":4,"path":"/workspace/a","bytes":0}`},
		{"a listing", end(api.SandboxExecActionFileList, 5, code(0), `{"entries":[]}`, ""), `{"session_id":"sb","action":"list_files","seq":5}`},
		{"the action failed", end(api.SandboxExecActionFileRead, 3, code(1), "no such file\n", ""),
			`{"session_id":"sb","action":"read_file","seq":3,"error":"no such file"}`},
		{"it failed silently", end(api.SandboxExecActionExec, 3, code(7), "", ""), `{"session_id":"sb","action":"exec","seq":3,"error":"the action exited 7"}`},
		{"agentd ended it", end(api.SandboxExecActionExec, 3, nil, "the action timed out", ""),
			`{"session_id":"sb","action":"exec","seq":3,"error":"the action timed out"}`},
		{"the session ended first", end(api.SandboxExecActionExec, 3, nil, "", "run_ended"),
			`{"session_id":"sb","action":"exec","seq":3,"error":"the session ended before the action finished (run_ended)"}`},
		{"an answer that is not JSON", end(api.SandboxExecActionExec, 3, code(0), "oops", ""),
			`{"session_id":"sb","action":"exec","seq":3,"error":"the action's answer could not be read"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := agenttools.SandboxEnd(tc.end).JSON(); got != tc.want {
				t.Fatalf("result = %s\nwant     %s", got, tc.want)
			}
		})
	}
}

// Shorter drops output from its start, the longer stream first, a file
// from its end, and always ends.
func TestSandboxResultShorter(t *testing.T) {
	result := agenttools.SandboxResult{SessionID: "sb", Action: "exec", Seq: 2, Stdout: strings.Repeat("o", 400) + "END", Stderr: "é" + strings.Repeat("e", 99)}
	shorter, ok := result.Shorter()
	if !ok || shorter.Stderr != result.Stderr || !strings.HasSuffix(shorter.Stdout, "END") || shorter.StdoutDropped != 100 ||
		len(shorter.Stdout) != 303 {
		t.Fatalf("the longer stream does not lose its start first: %d bytes, %d dropped", len(shorter.Stdout), shorter.StdoutDropped)
	}
	steps := 0
	for ok {
		if result, ok = result.Shorter(); !utf8.ValidString(result.Stderr) || !utf8.ValidString(result.Stdout) {
			t.Fatalf("step %d cut a rune: %q", steps, result.Stderr)
		}
		if steps++; steps > 500 {
			t.Fatal("shortening does not end")
		}
	}
	if result.Stdout != "" || result.Stderr != "" || result.StdoutDropped != 403 || result.StderrDropped != 101 {
		t.Fatalf("what is left: %+v", result)
	}

	file := agenttools.SandboxResult{Content: strings.Repeat("QUJD", 10), Encoding: "base64"}
	cut, ok := file.Shorter()
	if !ok || !cut.Truncated || len(cut.Content) != 28 || !strings.HasPrefix(file.Content, cut.Content) {
		t.Fatalf("a base64 file is cut to %d bytes, truncated %v", len(cut.Content), cut.Truncated)
	}
	entries := agenttools.SandboxResult{Entries: []json.RawMessage{[]byte(`1`), []byte(`2`), []byte(`3`)}}
	if cut, ok := entries.Shorter(); !ok || len(cut.Entries) != 1 || !cut.Truncated {
		t.Fatalf("a listing is cut to %d entries", len(cut.Entries))
	}
	if _, ok := (agenttools.SandboxResult{SessionID: "sb", Action: "exec"}).Shorter(); ok {
		t.Fatal("a result with nothing to drop was shortened")
	}
}

// gregale_browser's result is read the same way behind every door.
func TestBrowserEnd(t *testing.T) {
	code := func(c int) *int { return &c }
	end := func(kind string, seq int, exit *int, output, outcome string) agenttools.ActionEnd {
		return agenttools.ActionEnd{SessionID: "sb", Kind: kind, Seq: seq, ExitCode: exit, Output: []byte(output), OutcomeCode: outcome}
	}
	tests := []struct {
		name string
		end  agenttools.ActionEnd
		want string
	}{
		{"the first action is open", end("navigate", 1, code(0), `{"url":"https://a.example/","title":"A","status":200,"text":"hi"}`, ""),
			`{"session_id":"sb","action":"open","seq":1,"url":"https://a.example/","title":"A","status":200,"text":"hi"}`},
		{"a later action keeps its kind", end("click", 3, code(0), `{"url":"https://a.example/b","elements":[{"ref":1}],"more_elements":true}`, ""),
			`{"session_id":"sb","action":"click","seq":3,"url":"https://a.example/b","elements":[{"ref":1}],"more_elements":true}`},
		{"a capture read", end("network", 4, code(0), ` {"entries":[{"seq":1}],"next_after":1} `, ""),
			`{"session_id":"sb","action":"network","seq":4,"capture":{"entries":[{"seq":1}],"next_after":1}}`},
		{"a CAPTCHA", end("snapshot", 2, code(0), `{"url":"https://a.example/","challenge":{"kind":"recaptcha"}}`, ""),
			`{"session_id":"sb","action":"snapshot","seq":2,"url":"https://a.example/","challenge":{"kind":"recaptcha"},"notice":` +
				strconv.Quote(agenttools.BrowserChallengeNotice) + `}`},
		{"an open dialog", end("click", 2, code(0), `{"url":"https://a.example/","dialog_open":{"type":"confirm"},"challenge":null}`, ""),
			`{"session_id":"sb","action":"click","seq":2,"url":"https://a.example/","notice":` +
				strconv.Quote(agenttools.BrowserDialogNotice) + `,"dialog_open":{"type":"confirm"}}`},
		{"a screenshot withheld for card details", end("snapshot", 2, code(0), `{"url":"https://a.example/","screenshot_withheld":true}`, ""),
			`{"session_id":"sb","action":"snapshot","seq":2,"url":"https://a.example/","screenshot_error":` +
				strconv.Quote(agenttools.BrowserScreenshotWithheld) + `}`},
		{"the action failed", end("click", 2, code(2), "no element has ref 9\n", ""),
			`{"session_id":"sb","action":"click","seq":2,"error":"no element has ref 9"}`},
		{"it failed silently", end("click", 2, code(3), "", ""), `{"session_id":"sb","action":"click","seq":2,"error":"the action exited 3"}`},
		{"the session ended first", end("click", 2, nil, "", "run_ended"),
			`{"session_id":"sb","action":"click","seq":2,"error":"the session ended before the action finished (run_ended)"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := agenttools.BrowserEnd(tc.end).JSON(); got != tc.want {
				t.Fatalf("result = %s\nwant     %s", got, tc.want)
			}
		})
	}
}

// Shorter drops the cheapest part first and always ends, and it points at
// result_url only where the result has one.
func TestBrowserResultShorter(t *testing.T) {
	raw := func(n int) []json.RawMessage {
		out := make([]json.RawMessage, n)
		for i := range out {
			out[i] = json.RawMessage(strconv.Itoa(i))
		}
		return out
	}
	result := agenttools.BrowserResult{SessionID: "sb", Action: "snapshot", Seq: 2, URL: "https://a.example/" + strings.Repeat("p", 400),
		Title: "A title", Text: strings.Repeat("t", 640), Elements: raw(100), Tabs: raw(3), Downloads: raw(4), Dialogs: raw(2)}
	steps := 0
	for {
		shorter, ok := result.Shorter()
		if !ok {
			break
		}
		if len(shorter.JSON()) >= len(result.JSON()) {
			t.Fatalf("step %d did not shorten the result: %s", steps, shorter.JSON())
		}
		if steps == 0 && (len(shorter.Elements) != 100 || !shorter.Truncated) {
			t.Fatalf("the text does not go first: %+v", shorter)
		}
		if result.Text == "" && len(result.Elements) == 100 && (len(shorter.Elements) != 40 || !shorter.MoreElements) {
			t.Fatalf("the elements are not cut to 40 first, but to %d", len(shorter.Elements))
		}
		if result, steps = shorter, steps+1; steps > 200 {
			t.Fatal("shortening does not end")
		}
	}
	want := agenttools.BrowserResult{SessionID: "sb", Action: "snapshot", Seq: 2, URL: result.URL, Truncated: true, MoreElements: true,
		Elements: result.Elements, Downloads: result.Downloads, Dialogs: result.Dialogs}
	if len(result.URL) != 256 || len(result.Elements) != 0 || len(result.Downloads) != 0 || len(result.Dialogs) != 0 ||
		result.JSON() != want.JSON() {
		t.Fatalf("what is left is %s", result.JSON())
	}

	capture := json.RawMessage(`{"entries":[{"seq":5},{"seq":6},{"seq":7},{"seq":8}],"next_after":8}`)
	halved, ok := agenttools.BrowserResult{Capture: capture}.Shorter()
	if !ok || string(halved.Capture) != `{"entries":[{"seq":5},{"seq":6}],"next_after":6,"shortened":true}` {
		t.Fatalf("a halved capture = %s", halved.Capture)
	}
	for url, wantError := range map[string]string{
		"": "the read's answer is too large for one message; ask for a smaller limit",
		"https://api.example/v1/sandboxes/sb/actions/2": "the read's answer is too large for one message; read it whole at result_url, " +
			"or ask for a smaller limit",
	} {
		dropped, _ := agenttools.BrowserResult{ResultURL: url, Capture: json.RawMessage(`{"entries":[{"seq":5}]}`)}.Shorter()
		if dropped.Capture != nil || dropped.Error != wantError {
			t.Errorf("result_url %q: capture %s, error %q", url, dropped.Capture, dropped.Error)
		}
	}
	for url, wantError := range map[string]string{
		"":                             "the extracted data is too large for one message",
		"https://api.example/v1/x/y/2": "the extracted data is too large for one message; read it whole at result_url",
	} {
		dropped, _ := agenttools.BrowserResult{ResultURL: url, Extract: json.RawMessage(`{"data":{}}`)}.Shorter()
		if dropped.Extract != nil || dropped.Error != wantError {
			t.Errorf("result_url %q: extract %s, error %q", url, dropped.Extract, dropped.Error)
		}
	}
}

// gregale_browse's result is read the same way behind every door.
func TestBrowseEnd(t *testing.T) {
	code := func(c int) *int { return &c }
	tests := []struct {
		name string
		end  agenttools.BrowseTaskEnd
		want agenttools.BrowseResult
	}{
		{"a fetch", agenttools.BrowseTaskEnd{SandboxID: "sb", URL: "https://a.example/", ExitCode: code(0),
			Output: []byte(`{"final_url":"https://a.example/x","status":200,"title":"A","text":"hello","truncated":true}`)},
			agenttools.BrowseResult{SandboxID: "sb", URL: "https://a.example/", FinalURL: "https://a.example/x", Status: 200, Title: "A",
				Text: "hello", Truncated: true}},
		{"a failed fetch", agenttools.BrowseTaskEnd{SandboxID: "sb", URL: "u", ExitCode: code(2), Output: []byte(" no such host \n")},
			agenttools.BrowseResult{SandboxID: "sb", URL: "u", Error: "no such host"}},
		{"a silent failure", agenttools.BrowseTaskEnd{SandboxID: "sb", URL: "u", ExitCode: code(3)},
			agenttools.BrowseResult{SandboxID: "sb", URL: "u", Error: "the fetch exited 3"}},
		{"exit 0 without JSON", agenttools.BrowseTaskEnd{SandboxID: "sb", URL: "u", ExitCode: code(0), Output: []byte("oops")},
			agenttools.BrowseResult{SandboxID: "sb", URL: "u", Error: "oops"}},
		{"a session that ended first", agenttools.BrowseTaskEnd{SandboxID: "sb", URL: "u", OutcomeCode: "run_ended",
			OutcomeMessage: strings.Repeat("m", agenttools.OutcomeTextMax+10)},
			agenttools.BrowseResult{SandboxID: "sb", URL: "u", Error: "the browser did not finish the fetch",
				Outcome: &api.AgentRunOutcome{Code: "run_ended", Message: strings.Repeat("m", agenttools.OutcomeTextMax)}}},
	}
	for _, tc := range tests {
		if got := agenttools.BrowseEnd(tc.end); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}

	result := agenttools.BrowseResult{Title: "héllo wörld", Text: strings.Repeat("é", 100), Error: "x"}
	for range 64 {
		shorter, ok := result.Shorter()
		if !ok {
			break
		}
		if !shorter.Truncated || !utf8.ValidString(shorter.Text) || !utf8.ValidString(shorter.Title) {
			t.Fatalf("a shorter result = %+v", shorter)
		}
		if shorter.Title != result.Title && (result.Text != "" || result.Error != "") {
			t.Fatal("the title was shortened before the text and error were gone")
		}
		result = shorter
	}
	if _, ok := result.Shorter(); ok || result.Text != "" || result.Title != "" || result.Error != "" {
		t.Fatalf("shortening did not end: %+v", result)
	}
}

// The gateway's gregale_desktop is the catalog's with every switched
// action off: a run gets no steps, found text, file dialogs, help from a
// person or typed secrets, and so no credentials.
func TestDesktopGatewayIsTheCatalogsFirstActions(t *testing.T) {
	full, gateway := agenttools.Desktop(agenttools.DesktopOptions{}), agenttools.DesktopGateway()
	if gateway.Name != full.Name || gateway.Description != full.GatewayDescription || gateway.Class != full.Class ||
		gateway.Sensitive != full.Sensitive || !reflect.DeepEqual(gateway.Actions, full.Actions) ||
		!reflect.DeepEqual(gateway.InputSchema, full.InputSchema) {
		t.Fatalf("the gateway's tool is not the catalog's: %+v", gateway)
	}
	props, _ := gateway.InputSchema["properties"].(map[string]any)
	for _, omitted := range []string{"credentials", "steps", "reason", "name"} {
		if _, ok := props[omitted]; ok {
			t.Errorf("the gateway takes %q", omitted)
		}
	}
	for _, action := range []string{"steps", "find_text", "choose_file", "request_help", "type_secret"} {
		if slices.Contains(gateway.Actions, action) || strings.Contains(gateway.Description, action) {
			t.Errorf("the gateway offers or describes %q", action)
		}
	}
	for _, action := range []string{"open", "screenshot", "click", "type", "key", "tree", "element", "zoom", "close"} {
		if !slices.Contains(gateway.Actions, action) {
			t.Errorf("the gateway has no %q", action)
		}
	}
	if gateway.InputSchema["additionalProperties"] != false || !slices.Contains(gateway.Limits, "AgentCapabilityImageMaxBytes") {
		t.Fatalf("the gateway's schema or limits: %v", gateway.Limits)
	}
	// A screenshot an action keeps always fits a gateway result.
	if api.AgentCapabilityImageMaxBytes < api.SandboxScreenshotMaxBytes {
		t.Fatalf("a kept screenshot of %d bytes does not fit a result's %d", api.SandboxScreenshotMaxBytes, api.AgentCapabilityImageMaxBytes)
	}
}

// gregale_desktop's result is read the same way behind every door.
func TestDesktopEnd(t *testing.T) {
	code := func(c int) *int { return &c }
	for _, tc := range []struct {
		name    string
		end     agenttools.ActionEnd
		want    string
		wantFit string
	}{
		{"open is the session's first action", agenttools.ActionEnd{Kind: "desktop_screenshot", Seq: 1, ExitCode: code(0), AskedScreenshot: true, ScreenshotBytes: 9},
			`{"session_id":"sb","action":"open","seq":1}`, ""},
		{"an output", agenttools.ActionEnd{Kind: "desktop_windows", Seq: 2, ExitCode: code(0), Output: []byte(" 0x1 Terminal\n")},
			`{"session_id":"sb","action":"windows","seq":2,"output":"0x1 Terminal"}`, ""},
		{"a scaled call names its screen", agenttools.ActionEnd{Kind: "desktop_key", Seq: 3, ExitCode: code(0), ScaleFrom: "1920x1080", ScreenshotBytes: 9},
			`{"session_id":"sb","action":"key","seq":3,"screen_width":1920,"screen_height":1080}`, "1280x720"},
		{"a screen that fits is not scaled", agenttools.ActionEnd{Kind: "desktop_key", Seq: 3, ExitCode: code(0), ScaleFrom: "1024x768", ScreenshotBytes: 9},
			`{"session_id":"sb","action":"key","seq":3}`, ""},
		{"a screenshot that was not kept", agenttools.ActionEnd{Kind: "desktop_click", Seq: 4, ExitCode: code(0), AskedScreenshot: true},
			fmt.Sprintf(`{"session_id":"sb","action":"click","seq":4,"screenshot_error":"the screenshot was not kept: the screen could not be captured, or it was over %d bytes"}`,
				api.SandboxScreenshotMaxBytes), ""},
		{"a failure, without the command's name", agenttools.ActionEnd{Kind: "desktop_launch", Seq: 5, ExitCode: code(1), Output: []byte("gregale-desktop: no program gimp"),
			AskedScreenshot: true}, `{"session_id":"sb","action":"launch","seq":5,"error":"no program gimp"}`, ""},
		{"a failure that printed nothing", agenttools.ActionEnd{Kind: "desktop_type", Seq: 6, ExitCode: code(3)},
			`{"session_id":"sb","action":"type","seq":6,"error":"the action exited 3"}`, ""},
		{"a session that ended", agenttools.ActionEnd{Kind: "desktop_type", Seq: 6, OutcomeCode: "run_ended", AskedScreenshot: true},
			`{"session_id":"sb","action":"type","seq":6,"error":"the session ended before the action finished (run_ended)"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.end.SessionID = "sb"
			result, fit := agenttools.DesktopEnd(tc.end)
			if got := result.JSON(); got != tc.want || fit != tc.wantFit {
				t.Fatalf("result = %s, fit %q\nwant     %s, fit %q", got, fit, tc.want, tc.wantFit)
			}
		})
	}
}

// A result too large for one message loses its output and error a quarter
// at a time, and nothing else.
func TestDesktopResultShorter(t *testing.T) {
	result := agenttools.DesktopResult{SessionID: "sb", Action: "tree", Seq: 2, Output: strings.Repeat("o", 400), ScreenWidth: 1920}
	shorter, ok := result.Shorter()
	if !ok || len(shorter.Output) != 300 || shorter.SessionID != "sb" || shorter.ScreenWidth != 1920 {
		t.Fatalf("shorter = %+v, %v", shorter, ok)
	}
	if _, ok := (agenttools.DesktopResult{SessionID: "sb", Action: "click", Seq: 2}).Shorter(); ok {
		t.Fatal("a result with no output or error was shortened")
	}
}
