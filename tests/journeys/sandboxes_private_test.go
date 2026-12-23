package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Private calls from sandbox sessions (ADR-20261223130000). Both checks skip
// where the installation has them off.

// skipPrivateOff skips where private is refused as off. The label under
// Gregale's reserved prefix makes a later check refuse the create, so
// nothing starts.
func (j *sandboxJourney) skipPrivateOff(t *testing.T, private map[string]any) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{
		"preset": "codex", "private": private, "labels": map[string]string{"gregale.dev/e2ej-probe": "x"},
	}, j.key)
	if res.err != nil {
		t.Fatalf("probe private access: %v", res.err)
	}
	if problemCode(res.body) == "sandbox_private_disabled" {
		t.Skipf("private sandbox calls are off on this installation: %s", tail(string(res.body), 300))
	}
}

// privateApp: an internal app answers a session that names it only once the
// app allows sandbox calls, and stops when the app takes that back.
func (j *sandboxJourney) privateApp(t *testing.T) {
	slug := j.tg.app(t, "sbx-private")
	private := map[string]any{"apps": []map[string]string{{"app": slug}}}
	j.skipPrivateOff(t, private)
	j.tg.deployVersion(t, slug, "v1")
	id := j.createSession(t, map[string]any{"private": private})
	token := j.waitReady(t, id)
	call := "curl -sS -m 60 -w '\\n%{http_code}' http://" + slug + ".internal/"

	if out := j.mustRunIn(t, id, token, call); !strings.HasSuffix(out, "403") || !strings.Contains(out, "sandbox_caller_environments") {
		t.Errorf("a call before the app allows sandboxes answered %q, want 403", tail(out, 300))
	}
	j.tg.ok(t, time.Minute, "app", slug, "--sandbox-callers", "production")
	if out := j.mustRunIn(t, id, token, call); !strings.HasSuffix(out, "200") || !strings.Contains(out, "v1") {
		t.Errorf("a call to the app answered %q, want 200 from v1", tail(out, 300))
	}
	if out := j.run(t, id, token, "", "getent hosts not-"+slug+".internal"); out.ExitCode == 0 {
		t.Errorf("an app the session was not given resolves: %q", out.Stdout)
	}
	j.tg.ok(t, time.Minute, "app", slug, "--sandbox-callers", "none")
	if out := j.mustRunIn(t, id, token, call); !strings.HasSuffix(out, "403") {
		t.Errorf("a call after the app takes access back answered %q, want 403", tail(out, 300))
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
}

// privateGroup: a session reaches a port that another session of its group
// serves on localhost, and a session of another group does not.
func (j *sandboxJourney) privateGroup(t *testing.T) {
	group := j.tg.slug("sbx-group")
	member := func(group, name string) map[string]any {
		return map[string]any{"private": map[string]any{"group": group, "name": name}}
	}
	j.skipPrivateOff(t, map[string]any{"group": group, "name": "db"})
	db := j.createSession(t, member(group, "db"))
	dbToken := j.waitReady(t, db)
	j.mustRunIn(t, db, dbToken, `nohup node -e 'require("net").createServer(c=>c.end("hello from db")).listen(5432,"127.0.0.1")' >/dev/null 2>&1 & sleep 1`)

	const ask = `node -e 'const c=require("net").connect(5432,"db.sandbox.internal");let s="";c.on("data",d=>s+=d).on("close",()=>{console.log(s||"nothing")}).on("error",e=>{})'`
	worker := j.createSession(t, member(group, "worker"))
	workerToken := j.waitReady(t, worker)
	if out := j.mustRunIn(t, worker, workerToken, ask); out != "hello from db" {
		t.Errorf("db.sandbox.internal:5432 answered %q", tail(out, 200))
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+worker, nil, j.key)

	stranger := j.createSession(t, member(group+"-2", "worker"))
	strangerToken := j.waitReady(t, stranger)
	if out := j.mustRunIn(t, stranger, strangerToken, ask); out != "nothing" {
		t.Errorf("a session of another group reached db: %q", tail(out, 200))
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+stranger, nil, j.key)
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+db, nil, j.key)
}
