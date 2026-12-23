package journeys

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// sandboxCheckpointWait bounds saving → ready: a capture of the session's
// memory and disk and its upload (ADR-20261209094558 §1).
const sandboxCheckpointWait = 5 * time.Minute

// sandboxVersionWait bounds a named volume version: a writer's final
// version as it closes, or one asked for with POST …/versions.
const sandboxVersionWait = 3 * time.Minute

// checkpointView is GET /v1/sandbox-checkpoints/{id}.
type checkpointView struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	StoredBytes int64 `json:"stored_bytes"`
}

// volumeView is GET /v1/sandbox-volumes/{id}.
type volumeView struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	WriterSandboxID    string `json:"writer_sandbox_id"`
	VersionRequestedAt string `json:"version_requested_at"`
	CopyFromVersion    string `json:"copy_from_version"`
	LatestVersion      *struct {
		ID string `json:"id"`
	} `json:"latest_version"`
}

// checkpoints: a checkpoint of a running session keeps its memory and disk,
// and every session started from it has both: a file outside /workspace and
// a process the source started (ADR-20261209094558 §1). Skips where
// checkpoints are off or the plan has none.
func (j *sandboxJourney) checkpoints(t *testing.T) {
	j.skipStorageHidden(t, sandboxCheckpointsCapability)
	src := j.createSession(t, map[string]any{})
	token := j.waitReady(t, src)
	j.mustRunIn(t, src, token, "echo kept > /tmp/kept.txt")
	keeper := j.data(http.MethodPost, src, token, "/exec", nil, map[string]any{
		"cmd": []string{"/bin/sh", "-c", "echo $$ > /tmp/keeper.pid; exec sleep 86400"}, "background": true,
	})
	if keeper.err != nil || keeper.status/100 != 2 {
		t.Fatalf("start a background process: %s", j.tg.redact(keeper.String()))
	}
	pid := j.mustRunIn(t, src, token, "for i in $(seq 50); do [ -s /tmp/keeper.pid ] && cat /tmp/keeper.pid && exit 0; sleep 0.2; done; exit 1")

	name := j.label + "-ckpt"
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+src+"/checkpoints", map[string]any{"name": name}, j.key)
	if res.err != nil {
		t.Fatalf("checkpoint: %v", res.err)
	}
	switch code := problemCode(res.body); {
	case code == "sandbox_unsupported":
		t.Skipf("checkpoints are switched off on this installation: %s", tail(string(res.body), 300))
	case code == "agent_limit" && strings.Contains(string(res.body), "SandboxCheckpointsMax") && problemLimit(res.body) == 0:
		t.Skipf("this account's plan has no checkpoints: %s", tail(string(res.body), 300))
	case res.status/100 != 2:
		t.Fatalf("checkpoint: %s", j.tg.redact(res.String()))
	}
	var k checkpointView
	if err := json.Unmarshal(res.body, &k); err != nil || k.ID == "" {
		t.Fatalf("checkpoint answered %s", tail(string(res.body), 300))
	}
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandbox-checkpoints/"+k.ID, nil, j.key) })
	start := time.Now()
	k = j.waitCheckpoint(t, k.ID)
	t.Logf("checkpoint ready in %s (%d bytes stored)", time.Since(start).Round(time.Millisecond), k.StoredBytes)

	// The source ends; the checkpoint outlives it.
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+src, nil, j.key)
	start = time.Now()
	res = j.tg.apiCall(http.MethodPost, "/v1/sandbox-checkpoints/"+k.ID+"/start", map[string]any{"count": 2}, j.key)
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("start from the checkpoint: %s", j.tg.redact(res.String()))
	}
	var started struct {
		Sessions []sandboxView `json:"sessions"`
	}
	if err := json.Unmarshal(res.body, &started); err != nil || len(started.Sessions) != 2 {
		t.Fatalf("start answered %s", tail(string(res.body), 300))
	}
	for _, s := range started.Sessions {
		id := s.ID
		t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	}
	for _, s := range started.Sessions {
		tok := j.waitReady(t, s.ID)
		if got := j.mustRunIn(t, s.ID, tok, "cat /tmp/kept.txt"); got != "kept" {
			t.Errorf("session %s from the checkpoint: /tmp/kept.txt holds %q, want kept", s.ID, got)
		}
		if out := j.run(t, s.ID, tok, "", "kill -0 "+pid); out.ExitCode != 0 {
			t.Errorf("session %s from the checkpoint has no copy of the source's process (pid %s)", s.ID, pid)
		}
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+s.ID, nil, j.key)
	}
	t.Logf("two sessions from the checkpoint checked in %s", time.Since(start).Round(time.Millisecond))
	if res := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-checkpoints/"+k.ID, nil, j.key); res.err != nil || res.status/100 != 2 {
		t.Errorf("delete the checkpoint: %s", j.tg.redact(res.String()))
	}
}

func (j *sandboxJourney) waitCheckpoint(t *testing.T, id string) checkpointView {
	t.Helper()
	deadline := time.Now().Add(sandboxCheckpointWait)
	for delay := 500 * time.Millisecond; ; delay = min(delay*2, 5*time.Second) {
		res := j.tg.apiCall(http.MethodGet, "/v1/sandbox-checkpoints/"+id, nil, j.key)
		var k checkpointView
		if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &k) != nil {
			t.Fatalf("read checkpoint %s: %s", id, j.tg.redact(res.String()))
		}
		switch k.State {
		case "ready":
			return k
		case "failed":
			msg := ""
			if k.Error != nil {
				msg = k.Error.Code + " " + k.Error.Message
			}
			t.Fatalf("checkpoint %s failed: %s", id, msg)
		}
		if time.Now().After(deadline) {
			t.Fatalf("checkpoint %s still %s after %s", id, k.State, sandboxCheckpointWait)
		}
		time.Sleep(delay)
	}
}

// namedVolumes: a named volume outlives its sessions (ADR-20261209094558
// §2):
//   - a writer's file is in the version it stores as it closes, and a
//     reader mounts that version read-only;
//   - a version asked of a running writer reaches a new reader;
//   - a volume made from a version holds its data;
//   - a fork of a reader mounts the same version;
//   - a paused writer's version holds what it wrote just before the pause.
//
// Skips where named volumes are off or the plan has none.
func (j *sandboxJourney) namedVolumes(t *testing.T) {
	j.skipStorageHidden(t, sandboxNamedVolumesCapability)
	data := j.createVolume(t, j.label+"-data", nil)
	if data.ID == "" {
		return
	}
	writer := j.createVolumeSession(t, data.Name, "/data", "rw")
	wtok := j.waitReady(t, writer)
	j.mustRunIn(t, writer, wtok, "echo one > /data/note.txt")
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+writer, nil, j.key)
	first := j.waitVolume(t, data.ID, func(v volumeView) bool { return v.WriterSandboxID == "" && v.LatestVersion != nil })

	reader := j.createVolumeSession(t, data.Name, "/data", "ro")
	rtok := j.waitReady(t, reader)
	if got := j.mustRunIn(t, reader, rtok, "cat /data/note.txt"); got != "one" {
		t.Errorf("a reader's /data/note.txt holds %q, want one", got)
	}
	if out := j.run(t, reader, rtok, "root", "echo two > /data/note.txt"); out.ExitCode == 0 {
		t.Errorf("a reader wrote to its read-only volume")
	}

	// A version on request reaches a new reader while the writer runs.
	writer = j.createVolumeSession(t, data.Name, "/data", "rw")
	wtok = j.waitReady(t, writer)
	j.mustRunIn(t, writer, wtok, "echo two > /data/note.txt")
	start := time.Now()
	if res := j.tg.apiCall(http.MethodPost, "/v1/sandbox-volumes/"+data.ID+"/versions", map[string]any{}, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("ask for a version: %s", j.tg.redact(res.String()))
	}
	j.waitVolume(t, data.ID, func(v volumeView) bool {
		return v.VersionRequestedAt == "" && v.LatestVersion != nil && v.LatestVersion.ID != first.LatestVersion.ID
	})
	t.Logf("requested version stored in %s", time.Since(start).Round(time.Millisecond))
	next := j.createVolumeSession(t, data.Name, "/data", "ro")
	ntok := j.waitReady(t, next)
	if got := j.mustRunIn(t, next, ntok, "cat /data/note.txt"); got != "two" {
		t.Errorf("a reader after the requested version reads %q, want two", got)
	}
	// The first reader still has the version it attached.
	if got := j.mustRunIn(t, reader, rtok, "cat /data/note.txt"); got != "one" {
		t.Errorf("the first reader's pinned version now reads %q, want one", got)
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+writer, nil, j.key)

	// A volume made from the first version holds its data.
	cp := j.createVolume(t, j.label+"-copy", map[string]any{"from_version": first.LatestVersion.ID})
	j.waitVolume(t, cp.ID, func(v volumeView) bool { return v.CopyFromVersion == "" && v.LatestVersion != nil })
	copied := j.createVolumeSession(t, cp.Name, "/copy", "ro")
	ctok := j.waitReady(t, copied)
	if got := j.mustRunIn(t, copied, ctok, "cat /copy/note.txt"); got != "one" {
		t.Errorf("the copied volume reads %q, want one", got)
	}

	// A fork of a reader mounts the same version.
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+next+"/fork", map[string]any{"count": 1}, j.key)
	switch {
	case res.err != nil:
		t.Fatalf("fork a reader: %v", res.err)
	case problemCode(res.body) == "sandbox_unsupported" || problemCode(res.body) == "agent_limit" && problemLimit(res.body) == 0:
		t.Logf("forks are not offered here; the fork check is skipped: %s", tail(string(res.body), 200))
	case res.status/100 != 2:
		t.Errorf("fork a reader: %s", j.tg.redact(res.String()))
	default:
		var forked struct {
			Forks []sandboxView `json:"forks"`
		}
		if err := json.Unmarshal(res.body, &forked); err != nil || len(forked.Forks) != 1 {
			t.Fatalf("fork answered %s", tail(string(res.body), 300))
		}
		fork := forked.Forks[0].ID
		t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+fork, nil, j.key) })
		ftok := j.waitReady(t, fork)
		if got := j.mustRunIn(t, fork, ftok, "cat /data/note.txt"); got != "two" {
			t.Errorf("the reader's fork reads %q, want two", got)
		}
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+fork, nil, j.key)
	}
	for _, id := range []string{reader, next, copied} {
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
	}
	j.pausedWriterVersion(t, data)
}

// pausedWriterVersion pauses an idle persistent writer and reads its volume
// from another session: the pause's version is all a reader has, and all
// that is left when the writer is deleted while paused.
func (j *sandboxJourney) pausedWriterVersion(t *testing.T, data volumeView) {
	t.Helper()
	j.waitVolume(t, data.ID, func(v volumeView) bool { return v.WriterSandboxID == "" })
	writer := j.createPersistentWith(t, map[string]any{"volumes": []map[string]any{{"volume": data.Name, "mount_path": "/data", "mode": "rw"}}})
	wtok := j.waitReady(t, writer)
	j.mustRunIn(t, writer, wtok, "echo paused > /data/note.txt")
	// Long enough to idle, too short for the guest to write back on its own.
	time.Sleep(4 * time.Second)
	if res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+writer+"/pause", map[string]any{}, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("pause the writer: %s", j.tg.redact(res.String()))
	}
	j.waitState(t, writer, "paused", sandboxPauseWait, "pausing", "ready", "frozen")
	reader := j.createVolumeSession(t, data.Name, "/data", "ro")
	rtok := j.waitReady(t, reader)
	if got := j.mustRunIn(t, reader, rtok, "cat /data/note.txt"); got != "paused" {
		t.Errorf("a reader of the paused writer's volume reads %q, want paused", got)
	}
	for _, id := range []string{reader, writer} {
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
	}
}

// createVolume creates a named volume deleted when t ends, skipping where
// named volumes are off or the plan has none.
func (j *sandboxJourney) createVolume(t *testing.T, name string, extra map[string]any) volumeView {
	t.Helper()
	body := map[string]any{"name": name, "size_gb": 1}
	for k, v := range extra {
		body[k] = v
	}
	if _, ok := extra["from_version"]; ok {
		delete(body, "size_gb")
	}
	res := j.tg.apiCall(http.MethodPost, "/v1/sandbox-volumes", body, j.key)
	if res.err != nil {
		t.Fatalf("create volume: %v", res.err)
	}
	switch code := problemCode(res.body); {
	case code == "sandbox_unsupported":
		t.Skipf("named volumes are switched off on this installation: %s", tail(string(res.body), 300))
	case code == "agent_limit" && strings.Contains(string(res.body), "SandboxNamedVolumesMax") && problemLimit(res.body) == 0:
		t.Skipf("this account's plan has no named volumes: %s", tail(string(res.body), 300))
	case res.status/100 != 2:
		t.Fatalf("create volume: %s", j.tg.redact(res.String()))
	}
	var v volumeView
	if err := json.Unmarshal(res.body, &v); err != nil || v.ID == "" {
		t.Fatalf("create volume answered %s", tail(string(res.body), 300))
	}
	// Sessions close before the volume deletes (cleanups run last-in first).
	t.Cleanup(func() { j.deleteVolume(v.ID) })
	return v
}

// deleteVolume deletes a volume once its sessions have ended.
func (j *sandboxJourney) deleteVolume(id string) {
	deadline := time.Now().Add(sandboxVersionWait)
	for time.Now().Before(deadline) {
		res := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-volumes/"+id, nil, j.key)
		if res.err == nil && (res.status/100 == 2 || res.status == http.StatusNotFound) {
			return
		}
		time.Sleep(3 * time.Second)
	}
}

// createVolumeSession opens a session attaching one named volume.
func (j *sandboxJourney) createVolumeSession(t *testing.T, volume, path, mode string) string {
	t.Helper()
	return j.createSession(t, map[string]any{"volumes": []map[string]any{{"volume": volume, "mount_path": path, "mode": mode}}})
}

func (j *sandboxJourney) waitVolume(t *testing.T, id string, done func(volumeView) bool) volumeView {
	t.Helper()
	deadline := time.Now().Add(sandboxVersionWait)
	for delay := 500 * time.Millisecond; ; delay = min(delay*2, 5*time.Second) {
		res := j.tg.apiCall(http.MethodGet, "/v1/sandbox-volumes/"+id, nil, j.key)
		var v volumeView
		if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &v) != nil {
			t.Fatalf("read volume %s: %s", id, j.tg.redact(res.String()))
		}
		if done(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("volume %s not there after %s: %+v", id, sandboxVersionWait, v)
		}
		time.Sleep(delay)
	}
}
