package journeys

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Upload limits (ADR-20270101090000): a session past its limit loses the
// internet and keeps running, and a higher limit opens it again.
func TestSandboxUploadLimit(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxupload")}
	j.key = tg.scopedKey(t, "sbx-upload-limit", "sandboxes:write")
	s := newStory(t)
	s.check("a_sandbox_past_its_limit_loses_the_internet", j.uploadLimit)
}

func (j *sandboxJourney) uploadLimit(t *testing.T) {
	create := map[string]any{"preset": "codex", "network": map[string]any{"mode": "web", "upload_limit_mb": 1}}
	if res := j.tg.apiCall(http.MethodGet, "/v1/sandbox-network-alerts", nil, j.key); res.status >= 400 {
		t.Logf("refused-connection alerts are off: %s", j.tg.redact(res.String()))
	}
	if probe := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", create, j.key); probe.status == http.StatusUnprocessableEntity || probe.status == http.StatusNotImplemented {
		t.Skipf("upload limits are off here: %s", j.tg.redact(probe.String()))
	} else if probe.status < 300 {
		id, _ := object(t, probe.body)["id"].(string)
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
	}
	id := j.createSession(t, create)
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	token := j.waitReady(t, id)
	get := func() (bool, string) {
		out := j.run(t, id, token, "user", "curl -sS -o /dev/null --max-time 15 https://example.com/")
		return out.ExitCode == 0, tail(out.Stderr, 200)
	}
	network := func() map[string]any {
		n, _ := object(t, j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+id, nil, j.key).body)["network"].(map[string]any)
		return n
	}
	if open, why := get(); !open {
		t.Fatalf("under the limit example.com does not answer: %s", why)
	}
	// example.com answers a POST without reading it all, so send until cut.
	j.run(t, id, token, "user", "head -c 3000000 /dev/urandom > /tmp/blob; for i in 1 2 3 4; do curl -sS -o /dev/null --max-time 20 --data-binary @/tmp/blob https://httpbin.org/post || break; done")
	if open, _ := get(); open {
		t.Errorf("past the limit example.com still answers; network = %v", network())
	}
	if out := j.run(t, id, token, "user", "echo alive"); out.ExitCode != 0 {
		t.Errorf("the session stopped at its limit: %s", tail(out.Stderr, 200))
	}
	eventually(t, "the API says the limit is reached", time.Minute, 2*time.Second, func() (bool, string) {
		n := network()
		u, _ := n["upload"].(map[string]any)
		return n["upload_limit_mb"] == float64(1) && u["limit_reached_at"] != nil, fmt.Sprint(n)
	})
	res := j.tg.run(t, time.Minute, "sandbox", "session", "network", "update", id, "--upload-limit", "100MB", "--json")
	j.skipCLIUnavailable(t, res, "upload limits", "SandboxUploadLimitMBMax")
	if res.exit != 0 {
		t.Fatalf("raising the limit: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	eventually(t, "the internet opens again", time.Minute, 2*time.Second, get)
}
