package journeys

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestSandboxSync is workspace sync (ADR-20261218140941) on one session of its
// own, short enough to run against production every day (the
// free-plan-journeys workflow, on the Hobby fixture). Syncs between sessions,
// `sandbox dev` and handoffs are in TestSandboxes.
func TestSandboxSync(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sync"), top: t}
	s := newStory(t)
	if !s.step("create_session", j.create) {
		return
	}
	if j.id == "" {
		t.Skip("sandbox sessions are not offered here")
	}
	if !s.step("session_ready", func(t *testing.T) { j.token = j.waitReady(t, j.id) }) {
		return
	}
	s.check("workspace_sync", j.workspaceSync)
	s.check("workspace_sync_safety", j.workspaceSyncSafety)
	s.check("workspace_sync_run", j.workspaceSyncRun)
	s.check("workspace_sync_review", j.workspaceSyncReview)
	s.check("workspace_sync_git", j.workspaceSyncGit)
	s.check("workspace_sync_lost_answer", j.workspaceSyncLostAnswer)
	s.step("close_session", j.close)
}

// workspaceSyncLostAnswer cuts the connection after the sandbox applied a
// push and before the CLI hears so, as a dropped network does. The next sync
// must know the files as its own:
//   - a file edited again here is sent, not reported as a conflict;
//   - a file changed back here stays as it is here, and is not overwritten by
//     the version the lost push left in the sandbox.
func (j *sandboxJourney) workspaceSyncLostAnswer(t *testing.T) {
	version := strings.TrimSpace(string(j.tg.ok(t, time.Minute, "version").stdout))
	if syncForgetsLostPush(version) {
		t.Skipf("%s predates syncs that remember a push without an answer", version)
	}
	d := j.newSyncDir(t, "lost", map[string]string{"again.txt": "v1", "back.txt": "v1", "gone.txt": "v1"})
	proxy := newAnswerDropper(t, j.tg.api)

	writeJourneyFiles(t, d.local, map[string]string{"again.txt": "v2", "back.txt": "v2"})
	d.remove(t, "gone.txt")
	env := []string{"FAAS_API=" + proxy.url}
	if j.tg.token == "" {
		env = append(env, "FAAS_TOKEN="+j.key) // the saved login is for the real address
	}
	res := j.tg.runWithEnv(t, env, 3*time.Minute, "sandbox", "session", "sync", j.id, d.local, "--to", d.remote, "--json")
	if proxy.dropped.Load() == 0 {
		t.Fatalf("no push went through the proxy: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	if res.exit == 0 {
		t.Fatal("a sync that never heard whether its push was applied exited 0")
	}
	const list = "cat again.txt back.txt; ls"
	if got := j.mustRunIn(t, j.id, j.token, "cd "+d.remote+" && "+list); got != "v2v2again.txt\nback.txt" {
		t.Fatalf("the push that lost its answer left %q in the sandbox", got)
	}

	writeJourneyFiles(t, d.local, map[string]string{"again.txt": "v3", "back.txt": "v1"})
	j.report(t, "the sync after a lost answer", d.sync(t, j.id), 0)
	if got := j.mustRunIn(t, j.id, j.token, "cd "+d.remote+" && "+list); got != "v3v1again.txt\nback.txt" {
		t.Errorf("the sandbox holds %q after the next sync", got)
	}
	if again, back := d.here("again.txt"), d.here("back.txt"); again != "v3" || back != "v1" {
		t.Errorf("here: again.txt %q, back.txt %q; want v3 and v1", again, back)
	}
}

var syncLostPushRC = regexp.MustCompile(`\bv?0\.1\.18-rc\.(\d+)\b`)

// syncForgetsLostPush reports whether `gregale version` names a release from
// before the fix, which came after rc.426.
func syncForgetsLostPush(version string) bool {
	m := syncLostPushRC.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	rc, err := strconv.Atoi(m[1])
	return err == nil && rc <= 426
}

// answerDropper passes requests on to an API and closes the connection in
// place of answering a push that succeeded.
type answerDropper struct {
	url     string
	dropped atomic.Int32
}

func newAnswerDropper(t *testing.T, api string) *answerDropper {
	t.Helper()
	target, err := url.Parse(api)
	if err != nil {
		t.Fatal(err)
	}
	a := &answerDropper{}
	errDropped := errors.New("the answer was dropped")
	srv := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(target) },
		ModifyResponse: func(res *http.Response) error {
			if strings.HasSuffix(res.Request.URL.Path, "/files:sync") && res.StatusCode < 300 {
				a.dropped.Add(1)
				return errDropped
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errDropped) {
				panic(http.ErrAbortHandler)
			}
			http.Error(w, fmt.Sprintf("proxy: %v", err), http.StatusBadGateway)
		},
		FlushInterval: -1,
	})
	t.Cleanup(srv.Close)
	a.url = srv.URL
	return a
}

func TestAnswerDropper(t *testing.T) {
	applied := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("path") == "conflict" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		applied++
		_, _ = fmt.Fprint(w, r.Header.Get("Authorization"))
	}))
	defer api.Close()
	proxy := newAnswerDropper(t, api.URL)
	post := func(path string) (int, error) {
		req, err := http.NewRequest(http.MethodPost, proxy.url+path, strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer k")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		return res.StatusCode, res.Body.Close()
	}
	if status, err := post("/v1/sandboxes/a/files:fetch"); err != nil || status != http.StatusOK || applied != 1 {
		t.Errorf("another call: %d %v, %d applied", status, err, applied)
	}
	if status, err := post("/v1/sandboxes/a/files:sync?path=conflict"); err != nil || status != http.StatusConflict {
		t.Errorf("a refused push: %d %v", status, err)
	}
	if status, err := post("/v1/sandboxes/a/files:sync"); err == nil || applied != 2 || proxy.dropped.Load() != 1 {
		t.Errorf("a push: %d %v, %d applied, %d dropped", status, err, applied, proxy.dropped.Load())
	}
}

func TestSyncForgetsLostPush(t *testing.T) {
	for version, want := range map[string]bool{
		"gregale v0.1.18-rc.426": true, `{"version":"v0.1.18-rc.99"}`: true,
		"gregale v0.1.18-rc.427": false, "gregale v0.1.19-rc.1": false, "gregale v0.1.18": false, "gregale dev": false,
	} {
		if got := syncForgetsLostPush(version); got != want {
			t.Errorf("%s: %t, want %t", version, got, want)
		}
	}
}
