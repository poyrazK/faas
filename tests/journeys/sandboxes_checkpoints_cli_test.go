package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// checkpointsCLI drives checkpoints and named volumes the way a customer
// does, through `gregale sandbox volume|checkpoint|session`
// (ADR-20261209094558):
//   - a volume has one writer: a second read-write attach, a checkpoint of
//     the writer and a delete of the written volume are refused with their
//     stable codes;
//   - `volume publish` stores a version that `volume version list` shows
//     and a read-only reader mounts;
//   - a checkpoint of that reader carries its read-only version, and both
//     `checkpoint start` and `session create --checkpoint` start sessions
//     holding the reader's memory and disk, with no token printed;
//   - `checkpoint delete` and `volume delete` clean up once sessions end.
//
// Skips where named volumes or checkpoints are off or the plan has none.
func (j *sandboxJourney) checkpointsCLI(t *testing.T) {
	j.skipStorageHidden(t, sandboxCheckpointsCapability, sandboxNamedVolumesCapability)
	vol := j.label + "-cli"
	res := j.tg.run(t, 2*time.Minute, "sandbox", "volume", "create", vol, "--size-gb", "1", "--label", "e2ej="+j.label, "--json")
	j.skipCLIUnavailable(t, res, "named volumes", "SandboxNamedVolumesMax")
	if res.exit != 0 {
		t.Fatalf("volume create: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	if v := object(t, res.stdout); v["name"] != vol {
		t.Fatalf("volume create printed %v, want name %s", v, vol)
	}
	// Sessions close before the volume deletes (cleanups run last-in first).
	t.Cleanup(func() { j.deleteVolume(vol) })

	writer := j.cliSession(t, "--preset", "codex", "--label", "e2ej="+j.label, "--volume", vol+":/data")
	wtok := j.waitReady(t, writer)
	j.mustRunIn(t, writer, wtok, "echo cli > /data/note.txt")

	// One writer at a time; a writer is neither checkpointed nor deleted.
	refusals := []struct {
		what string
		args []string
		code string
	}{
		{"a second writer", []string{"sandbox", "session", "create", "--json", "--preset", "codex", "--label", "e2ej=" + j.label, "--volume", vol + ":/data"}, "sandbox_volume_in_use"},
		{"a checkpoint of the writer", []string{"sandbox", "checkpoint", "create", writer, "--name", j.label + "-cli-rw", "--json"}, "sandbox_volume_rw_attached"},
		{"a delete of the written volume", []string{"sandbox", "volume", "delete", vol, "--json"}, "sandbox_volume_in_use"},
	}
	for _, r := range refusals {
		res := j.tg.run(t, 2*time.Minute, r.args...)
		if res.exit == 0 {
			for _, doc := range objects(t, res.stdout) {
				if id, _ := doc["id"].(string); id != "" && strings.HasPrefix(r.what, "a second") {
					j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
				}
			}
			t.Errorf("%s succeeded; want %s", r.what, r.code)
			continue
		}
		got := res.problemCode()
		if got == "sandbox_unsupported" || got == "agent_limit" && problemLimit(res.stderr) == 0 {
			t.Logf("%s: not offered here (%s); skipped", r.what, got)
			continue
		}
		if got != r.code {
			t.Errorf("%s: code %q, want %s: %s", r.what, got, r.code, j.tg.redact(tail(string(res.stderr), 300)))
		}
	}

	// publish waits for the version; version list shows it.
	start := time.Now()
	res = j.tg.run(t, sandboxVersionWait+time.Minute, "sandbox", "volume", "publish", vol, "--json")
	if res.exit != 0 {
		t.Fatalf("volume publish: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	latest, _ := object(t, res.stdout)["latest_version"].(map[string]any)
	version, _ := latest["id"].(string)
	if version == "" {
		t.Fatalf("volume publish printed no latest_version: %s", tail(string(res.stdout), 500))
	}
	t.Logf("published version %s in %s", version, time.Since(start).Round(time.Millisecond))
	res = j.tg.run(t, time.Minute, "sandbox", "volume", "version", "list", vol, "--json")
	if res.exit != 0 || !hasObject(objects(t, res.stdout), "id", version) {
		t.Errorf("volume version list does not show %s: exit %d: %s", version, res.exit, tail(string(res.stdout)+string(res.stderr), 500))
	}

	reader := j.cliSession(t, "--preset", "codex", "--label", "e2ej="+j.label, "--volume", vol+":/data:ro@"+version)
	rtok := j.waitReady(t, reader)
	if got := j.mustRunIn(t, reader, rtok, "cat /data/note.txt"); got != "cli" {
		t.Errorf("the reader's /data/note.txt holds %q, want cli", got)
	}
	j.mustRunIn(t, reader, rtok, "echo kept > /tmp/kept.txt")

	// A checkpoint of the reader carries its read-only version.
	ckpt := j.label + "-cli"
	start = time.Now()
	res = j.tg.run(t, sandboxCheckpointWait+time.Minute, "sandbox", "checkpoint", "create", reader, "--name", ckpt, "--label", "e2ej="+j.label, "--json")
	j.skipCLIUnavailable(t, res, "checkpoints", "SandboxCheckpointsMax")
	if res.exit != 0 {
		t.Fatalf("checkpoint create: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandbox-checkpoints/"+ckpt, nil, j.key) })
	if k := object(t, res.stdout); k["state"] != "ready" || k["name"] != ckpt {
		t.Fatalf("checkpoint create printed %v, want %s ready", k, ckpt)
	}
	t.Logf("checkpoint ready in %s", time.Since(start).Round(time.Millisecond))
	res = j.tg.run(t, time.Minute, "sandbox", "checkpoint", "list", "--json")
	if res.exit != 0 || !hasObject(objects(t, res.stdout), "name", ckpt) {
		t.Errorf("checkpoint list does not show %s: exit %d: %s", ckpt, res.exit, tail(string(res.stdout)+string(res.stderr), 500))
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+reader, nil, j.key)

	// checkpoint start never prints the sessions' tokens.
	res = j.tg.run(t, 2*time.Minute, "sandbox", "checkpoint", "start", ckpt, "--count", "1", "--json")
	if res.exit != 0 {
		t.Fatalf("checkpoint start: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	started := objects(t, res.stdout)
	if len(started) != 1 {
		t.Fatalf("checkpoint start printed %d sessions, want 1: %s", len(started), tail(string(res.stdout), 500))
	}
	if tok, _ := started[0]["token"].(string); tok != "" {
		t.Errorf("checkpoint start printed the session's token")
	}
	fromStart, _ := started[0]["id"].(string)
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+fromStart, nil, j.key) })
	fromCreate := j.cliSession(t, "--checkpoint", ckpt)
	for _, id := range []string{fromStart, fromCreate} {
		tok := j.waitReady(t, id)
		if got := j.mustRunIn(t, id, tok, "cat /tmp/kept.txt"); got != "kept" {
			t.Errorf("session %s from the checkpoint: /tmp/kept.txt holds %q, want kept", id, got)
		}
		if got := j.mustRunIn(t, id, tok, "cat /data/note.txt"); got != "cli" {
			t.Errorf("session %s from the checkpoint: /data/note.txt holds %q, want cli", id, got)
		}
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
	}

	if res := j.tg.run(t, time.Minute, "sandbox", "checkpoint", "delete", ckpt); res.exit != 0 {
		t.Errorf("checkpoint delete: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 300)))
	} else if res := j.tg.run(t, time.Minute, "sandbox", "checkpoint", "get", ckpt, "--json"); res.exit == 0 {
		t.Errorf("checkpoint get still finds %s after delete", ckpt)
	}
	// The writer's final version stores as it closes; the volume deletes after.
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+writer, nil, j.key)
	deadline := time.Now().Add(sandboxVersionWait)
	for {
		res := j.tg.run(t, time.Minute, "sandbox", "volume", "delete", vol, "--json")
		if res.exit == 0 {
			break
		}
		if res.problemCode() != "sandbox_volume_in_use" || time.Now().After(deadline) {
			t.Errorf("volume delete: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 300)))
			break
		}
		time.Sleep(5 * time.Second)
	}
}

// cliSession opens one session with `gregale sandbox session create`,
// closed when t ends.
func (j *sandboxJourney) cliSession(t *testing.T, flags ...string) string {
	t.Helper()
	res := j.tg.run(t, 3*time.Minute, append([]string{"sandbox", "session", "create", "--json"}, flags...)...)
	if res.exit != 0 {
		t.Fatalf("session create %v: exit %d: %s", flags, res.exit, j.tg.redact(tail(string(res.stderr), 500)))
	}
	docs := objects(t, res.stdout)
	if len(docs) != 1 {
		t.Fatalf("session create printed %s", tail(string(res.stdout), 500))
	}
	id, _ := docs[0]["id"].(string)
	if id == "" {
		t.Fatalf("session create printed no id: %s", tail(string(res.stdout), 500))
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	return id
}

// skipCLIUnavailable skips when a feature is switched off or the plan's
// limit for it is zero.
func (j *sandboxJourney) skipCLIUnavailable(t *testing.T, res cliResult, what, limit string) {
	t.Helper()
	if res.exit == 0 {
		return
	}
	switch code := res.problemCode(); {
	case code == "sandbox_unsupported":
		t.Skipf("%s are switched off on this installation: %s", what, tail(string(res.stderr), 300))
	case code == "agent_limit" && strings.Contains(string(res.stderr), limit) && problemLimit(res.stderr) == 0:
		t.Skipf("this account's plan has no %s: %s", what, tail(string(res.stderr), 300))
	}
}

func hasObject(docs []map[string]any, key, want string) bool {
	for _, d := range docs {
		if d[key] == want {
			return true
		}
	}
	return false
}
