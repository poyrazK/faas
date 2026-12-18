package sandboxdata_test

// adr: 20261212122259 — files watch streams a directory's changes as
// server-sent events, within the token's command timeout.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// watchGuest answers file_watch: "old" is a guest without the op, "gone" a
// directory that does not exist; anything else is ready, two changes and
// three dropped, then a timeout.
func watchGuest(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	switch req.Path {
	case "old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: `unknown op "file_watch"`}
	case "oldnode":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "the sandbox request is not valid JSON"}
	case "gone":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeNotFound, Message: "gone does not exist"}
	}
	if err := call.Event(sandboxproto.WatchFrame{Ready: true}); err != nil {
		return nil, err
	}
	if err := call.Event(sandboxproto.WatchFrame{Events: []sandboxproto.WatchEvent{{Name: "a.txt", Type: sandboxproto.WatchCreate},
		{Name: "src", Type: sandboxproto.WatchRemove, IsDir: true}}, Dropped: 3}); err != nil {
		return nil, err
	}
	return sandboxproto.WatchResult{Reason: sandboxproto.WatchEndTimeout, Events: 2, Dropped: 3}, nil
}

func TestFileWatchStreamsChanges(t *testing.T) {
	f := newFixture(t)
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:watch?path=src&recursive=true&timeout_ms=5000", f.token(t, placed()), nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status = %d, body %q", rec.Code, body)
	}
	want := []string{
		"event: ready\ndata: {}\n\n",
		"event: change\ndata: {\"name\":\"a.txt\",\"type\":\"create\"}\n\n",
		"event: change\ndata: {\"name\":\"src\",\"type\":\"remove\",\"is_dir\":true}\n\n",
		"event: dropped\ndata: {\"dropped\":3}\n\n",
		"event: end\ndata: {\"reason\":\"timeout\",\"events\":2,\"dropped\":3}\n\n",
	}
	at := 0
	for _, w := range want {
		i := strings.Index(body[at:], w)
		if i < 0 {
			t.Fatalf("missing %q in order in %q", w, body)
		}
		at += i + len(w)
	}
	req := f.vmmd.requests()[0]
	if req.Op != sandboxproto.OpFileWatch || req.Path != "src" || !req.Recursive || req.TimeoutMillis != 5000 {
		t.Fatalf("guest request = %+v", req)
	}
}

func TestFileWatchTimeouts(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		want        int64
	}{
		{"default", "", 60_000},
		{"zero is the plan's command cap", "&timeout_ms=0", 300_000},
	} {
		f := newFixture(t)
		if rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:watch?path=src"+tc.query, f.token(t, placed()), nil); rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d %s", tc.name, rec.Code, rec.Body)
		}
		if got := f.vmmd.requests()[0].TimeoutMillis; got != tc.want {
			t.Errorf("%s: timeout = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestFileWatchRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, query, code string
		status            int
	}{
		{"over the plan", "path=src&timeout_ms=300001", api.CodeAgentLimit, http.StatusForbidden},
		{"bad timeout", "path=src&timeout_ms=soon", api.CodeValidation, http.StatusBadRequest},
		{"bad recursive", "path=src&recursive=maybe", api.CodeValidation, http.StatusBadRequest},
		{"older guest", "path=old", api.CodeSandboxUnsupported, http.StatusUnprocessableEntity},
		{"bad passive", "path=src&passive=often", api.CodeValidation, http.StatusBadRequest},
		{"passive on an older node", "path=oldnode&passive=true", api.CodeSandboxUnsupported, http.StatusUnprocessableEntity},
		{"no directory", "path=gone", "", http.StatusNotFound},
	} {
		f := newFixture(t)
		rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:watch?"+tc.query, f.token(t, placed()), nil)
		if rec.Code != tc.status || (tc.code != "" && problemCode(t, rec) != tc.code) {
			t.Errorf("%s: status = %d, body %s", tc.name, rec.Code, rec.Body)
		}
	}
}

// adr: 20261218140941 slice 4 — a passive watch reaches vmmd marked
// passive and never resumes a paused session.
func TestPassiveFileWatch(t *testing.T) {
	res := &fakeResumer{}
	f := newFixture(t, withResumer(res))
	res.fresh = f.token(t, placed())
	rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:watch?path=src&recursive=true&passive=true&timeout_ms=0", f.token(t, placed()), nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: ready") {
		t.Fatalf("passive watch = %d %s", rec.Code, rec.Body)
	}
	if req := f.vmmd.requests()[0]; !req.Passive || !req.Recursive {
		t.Fatalf("guest request = %+v", req)
	}
	stale := placed()
	stale.InstanceID = "vm-old" // the VM the session ran on before its pause
	rec = f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:watch?path=src&passive=true", f.token(t, stale), nil)
	if rec.Code == http.StatusOK || len(res.asked()) != 0 {
		t.Fatalf("passive watch on a paused session = %d, asked apid %d times", rec.Code, len(res.asked()))
	}
	// The same watch, not passive, resumes it.
	if rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/files:watch?path=src", f.token(t, stale), nil); rec.Code != http.StatusOK || len(res.asked()) == 0 {
		t.Fatalf("active watch on a paused session = %d, asked apid %d times", rec.Code, len(res.asked()))
	}
}
