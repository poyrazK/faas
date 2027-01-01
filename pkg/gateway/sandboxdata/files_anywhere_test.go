package sandboxdata_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// adr: 20270101094500 — an absolute path outside the workspace reaches the
// guest as one, with the user asked for; a path inside it stays as it was,
// whatever the user.
func TestFilesAnywhere(t *testing.T) {
	f := newFixture(t)
	tok := f.token(t, placed())
	const base = "/v1/sandboxes/sbx-1"
	for _, tc := range []struct {
		name, method, path, body string
		want                     sandboxproto.Request
	}{
		{"write outside", http.MethodPut, "/files?path=/opt/a&parents=true&run_as=root", "x",
			sandboxproto.Request{Op: sandboxproto.OpFileWrite, Path: "/opt/a", Parents: true, RunAs: "root", Filesystem: true}},
		{"read outside", http.MethodGet, "/files?path=/opt/a", "",
			sandboxproto.Request{Op: sandboxproto.OpFileRead, Path: "/opt/a", Filesystem: true}},
		{"up and out", http.MethodGet, "/files:stat?path=/workspace/../opt/a", "",
			sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: "/workspace/../opt/a", Filesystem: true}},
		{"rename out", http.MethodPost, "/files:rename", `{"from":"b","to":"/opt/b","run_as":"root"}`,
			sandboxproto.Request{Op: sandboxproto.OpFileRename, Path: "/workspace/b", To: "/opt/b", RunAs: "root", Filesystem: true}},
		{"remove outside", http.MethodPost, "/files:remove", `{"path":"/opt/b","recursive":true}`,
			sandboxproto.Request{Op: sandboxproto.OpFileRemove, Path: "/opt/b", Recursive: true, Filesystem: true}},
		{"stat inside", http.MethodGet, "/files:stat?path=/workspace/a&run_as=root", "",
			sandboxproto.Request{Op: sandboxproto.OpFileStat, Path: "/workspace/a"}},
		{"relative stays inside", http.MethodGet, "/files:list?path=../etc&run_as=root", "",
			sandboxproto.Request{Op: sandboxproto.OpFileList, Path: "../etc"}},
	} {
		before := len(f.vmmd.requests())
		f.do(t, tc.method, base+tc.path, tok, strings.NewReader(tc.body))
		seen := f.vmmd.requests()
		if len(seen) != before+1 {
			t.Fatalf("%s: %d guest requests, want 1", tc.name, len(seen)-before)
		}
		got := seen[before]
		if got.Op != tc.want.Op || got.Path != tc.want.Path || got.To != tc.want.To || got.RunAs != tc.want.RunAs ||
			got.Filesystem != tc.want.Filesystem || got.Parents != tc.want.Parents || got.Recursive != tc.want.Recursive {
			t.Errorf("%s: guest request %+v, want %+v", tc.name, got, tc.want)
		}
	}
	rec := f.do(t, http.MethodGet, base+"/files?path=/opt/a&run_as=nobody", tok, nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("another user: status = %d, body %s", rec.Code, rec.Body)
	}
}

// A guest from before the field refuses it, which the caller learns as an
// unsupported call rather than as bad input.
func TestFilesAnywhereOnAnOlderGuest(t *testing.T) {
	f := newFixture(t)
	f.vmmd.oldFilesGuest = true
	tok := f.token(t, placed())
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:stat?path=/etc/hosts", tok, nil)
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported || !strings.Contains(rec.Body.String(), "files outside /workspace") {
		t.Errorf("files: status = %d, body %s", rec.Code, rec.Body)
	}
	rec = f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/code", tok, strings.NewReader(`{"code":"1","envs":{"A":"1"}}`))
	if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
		t.Errorf("envs: status = %d, body %s", rec.Code, rec.Body)
	}
}

// adr: 20270101094500 — a run without a context goes to its language's
// default one, a run naming a context too is refused, and an image without the language says
// so, streamed or not.
func TestCodeLanguages(t *testing.T) {
	f := newFixture(t)
	tok := f.token(t, placed())
	const code = "/v1/sandboxes/sbx-1/code"
	for body, want := range map[string]string{
		`{"code":"1"}`:                         "",
		`{"code":"1","language":"python"}`:     "",
		`{"code":"1","language":"js"}`:         "defaultjs",
		`{"code":"1","language":"typescript"}`: "defaultjs",
		`{"code":"1","language":"bash"}`:       "defaultbash",
		`{"code":"1","context":"abc12"}`:       "abc12",
	} {
		rec := f.do(t, http.MethodPost, code, tok, strings.NewReader(body))
		seen := f.vmmd.requests()
		if got := seen[len(seen)-1].Context; rec.Code != http.StatusOK || got != want {
			t.Errorf("%s: status %d, context %q, want %q", body, rec.Code, got, want)
		}
	}
	sent := len(f.vmmd.requests())
	rec := f.do(t, http.MethodPost, code, tok, strings.NewReader(`{"code":"1","language":"bash","context":"abc12"}`))
	if rec.Code != http.StatusBadRequest || problemCode(t, rec) != api.CodeValidation || len(f.vmmd.requests()) != sent {
		t.Errorf("a context and a language: status %d, body %s", rec.Code, rec.Body)
	}
	f.do(t, http.MethodPost, code+"/contexts", tok, strings.NewReader(`{"language":"ts"}`))
	seen := f.vmmd.requests()
	if got := seen[len(seen)-1].Language; got != "typescript" {
		t.Errorf("created a context for %q, want typescript", got)
	}
	f.do(t, http.MethodPost, code, tok, strings.NewReader(`{"code":"1","envs":{"A":"1"}}`))
	seen = f.vmmd.requests()
	if got := seen[len(seen)-1].CodeEnv["A"]; got != "1" {
		t.Errorf("the run's A = %q, want 1", got)
	}
	f.vmmd.pythonOnly = true
	for _, accept := range []string{"application/json", "text/event-stream"} {
		rec := f.do(t, http.MethodPost, code, tok, strings.NewReader(`{"code":"1","language":"bash"}`), "Accept", accept)
		if rec.Code != http.StatusUnprocessableEntity || problemCode(t, rec) != api.CodeSandboxUnsupported {
			t.Errorf("%s, an image with python only: status %d, body %s", accept, rec.Code, rec.Body)
		}
	}
}
