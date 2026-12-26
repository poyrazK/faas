package journeys

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// connector (ADR-20261226073706): the CLI runs a connector on this machine, a
// session reaches the one service it lists, a session without access does not,
// and deleting the connector cuts it off. Needs `sandbox connector` in the CLI
// and a paid account; skips where connectors are off.
func (j *sandboxJourney) connector(t *testing.T) {
	name := j.tg.slug("office")
	created := j.tg.apiCall(http.MethodPost, "/v1/sandbox-connectors", map[string]any{"name": name}, j.key)
	if created.err != nil {
		t.Fatalf("create connector: %v", created.err)
	}
	if problemCode(created.body) == "sandbox_connectors_disabled" {
		t.Skipf("sandbox connectors are off on this installation: %s", tail(string(created.body), 300))
	}
	token, _ := object(t, string(created.body))["token"].(string)
	if token == "" {
		t.Fatalf("create connector answered %d without a token", created.status)
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandbox-connectors/"+name, nil, j.key) })

	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello from the office") }))
	t.Cleanup(local.Close)
	j.startConnector(t, token, "wiki="+local.Listener.Addr().String())
	j.waitConnector(t, name, "connected")

	private := map[string]any{"connectors": []map[string]any{{"connector": name, "services": []string{"wiki", "unlisted"}}}}
	id := j.createSession(t, map[string]any{"private": private})
	sessionToken := j.waitReady(t, id)
	call := func(service string) string {
		return "curl -sS -m 30 http://" + service + "." + name + ".connector.internal/"
	}
	if out := j.mustRunIn(t, id, sessionToken, call("wiki")); out != "hello from the office" {
		t.Errorf("the connector's service answered %q", tail(out, 300))
	}
	if out := j.run(t, id, sessionToken, "", call("unlisted")); out.ExitCode == 0 {
		t.Errorf("a service the connector does not list answered %q", tail(out.Stdout, 300))
	}
	if out := j.run(t, id, sessionToken, "", "getent hosts other."+name+".connector.internal"); out.ExitCode == 0 {
		t.Errorf("a service the session was not given resolves: %q", out.Stdout)
	}
	if res := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-connectors/"+name, nil, j.key); res.status != http.StatusNoContent {
		t.Errorf("delete connector answered %d", res.status)
	}
	if out := j.run(t, id, sessionToken, "", call("wiki")); out.ExitCode == 0 {
		t.Errorf("the service answered after its connector was deleted: %q", tail(out.Stdout, 300))
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
}

// startConnector runs `gregale sandbox connector run` until the test ends.
func (j *sandboxJourney) startConnector(t *testing.T, token, service string) {
	t.Helper()
	if _, _, err := net.SplitHostPort(service[strings.Index(service, "=")+1:]); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), j.tg.cli, "sandbox", "connector", "run", "--service", service)
	cmd.Env = append(j.tg.cliEnv("unused"), "GREGALE_CONNECTOR_TOKEN="+token)
	log, err := os.Create(filepath.Join(t.TempDir(), "connector.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the connector: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = log.Close()
		if b, err := os.ReadFile(log.Name()); err == nil && t.Failed() {
			t.Logf("connector output:\n%s", j.tg.redact(tail(string(b), 3000)))
		}
	})
}

func (j *sandboxJourney) waitConnector(t *testing.T, name, state string) {
	t.Helper()
	var last string
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		res := j.tg.apiCall(http.MethodGet, "/v1/sandbox-connectors", nil, j.key)
		if last = string(res.body); strings.Contains(last, `"name":"`+name+`","state":"`+state+`"`) {
			return
		}
	}
	t.Fatalf("the connector is not %s: %s", state, tail(last, 300))
}
