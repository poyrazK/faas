package journeys

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestSandboxBrowserRecording: a browser session created with record
// (ADR-20261201081510) keeps its screen and action timeline after it
// closes. The journey browses a few of its own pages, closes the session,
// then reads the recording, its timeline, a segment and the replay page,
// shows it with the CLI and deletes it.
//
// Where recordings are switched off, or the plan has none, create refuses
// record and the journey skips.
func TestSandboxBrowserRecording(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxr"), top: t}
	r := &browserRecording{b: &browserFeatures{j: j}}
	s := newStory(t)
	if !s.step("create_recorded_session", r.create) {
		return
	}
	if j.id == "" {
		t.Skip("recorded browser sessions are not offered here")
	}
	if !s.step("browse_and_close", r.browseAndClose) {
		return
	}
	if !s.step("recording_finished", r.waitFinished) {
		return
	}
	s.check("timeline_joins_actions", r.timeline)
	s.check("segment_and_player", r.segmentAndPlayer)
	s.check("cli_recording_get", r.cli)
	s.check("delete_recording", r.delete)
}

// browserRecordingWait bounds how long a closed session's recording takes
// to finish: vmmd uploads the last segments when the session closes.
const browserRecordingWait = 3 * time.Minute

type browserRecording struct {
	b   *browserFeatures
	rec sandboxBrowserRecordingView
}

type sandboxBrowserRecordingView struct {
	SandboxID  string `json:"sandbox_id"`
	State      string `json:"state"`
	Truncated  bool   `json:"truncated"`
	Bytes      int64  `json:"bytes"`
	Frames     int64  `json:"frames"`
	DurationMS int64  `json:"duration_ms"`
	PlayerURL  string `json:"player_url"`
	Segments   []struct {
		N      int    `json:"n"`
		Frames int64  `json:"frames"`
		Bytes  int64  `json:"bytes"`
		URL    string `json:"url"`
	} `json:"segments"`
}

func (r *browserRecording) route() string {
	return "/v1/sandboxes/" + r.b.j.id + "/recording"
}

// create opens a recorded browser session without web access, so its
// browser can load the session's own localhost pages.
func (r *browserRecording) create(t *testing.T) {
	j := r.b.j
	j.key, _ = j.tg.scopedKeyWithID(t, j.cleanupOwner(t), "sandbox", "deploy:write", "sandboxes:write")
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"browser": true, "ram_mb": 2048, "record": true,
		"labels": map[string]string{"e2ej": j.label}, "preset": "codex"}, j.key)
	if res.err != nil || res.status/100 != 2 {
		j.skipUnavailable(t, res)
		switch code := problemCode(res.body); {
		case code == "sandbox_unsupported" && strings.Contains(string(res.body), "record"):
			t.Skipf("recordings are switched off here: %s", tail(string(res.body), 300))
		case code == "agent_limit" && strings.Contains(string(res.body), "SandboxBrowserRecordingMaxMB"):
			t.Skipf("this account's plan has no recordings: %s", tail(string(res.body), 300))
		case notReleased(code, res.body):
			t.Skip("record is not released here")
		}
		t.Fatalf("create the recorded session: %s", j.tg.redact(res.String()))
	}
	var v sandboxView
	if json.Unmarshal(res.body, &v) != nil || v.ID == "" {
		t.Fatalf("create answered no id: %s", tail(string(res.body), 500))
	}
	j.id = v.ID
	key, id := j.key, v.ID
	j.cleanupOwner(t).Cleanup(func() {
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id+"/recording", nil, key)
		j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, key)
	})
	j.token = j.waitReady(t, j.id)
}

// browseAndClose loads pages that repaint, long enough for the recorder to
// close a segment (SandboxBrowserRecordingSegmentSec, 10 s), then closes
// the session so the recording finishes.
func (r *browserRecording) browseAndClose(t *testing.T) {
	b := r.b
	b.j.mustRun(t, "", browserFeaturesServer)
	for _, page := range []string{"/page", "/form", "/locale", "/login"} {
		b.open(t, page)
	}
	b.mustAct(t, map[string]any{"kind": "wait", "wait_for": "ms", "wait_ms": 12000})
	res := b.j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+b.j.id, nil, b.j.key)
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("close the session: %s", b.j.tg.redact(res.String()))
	}
}

// waitFinished polls the recording until it is finished, with frames in
// at least one segment.
func (r *browserRecording) waitFinished(t *testing.T) {
	j := r.b.j
	var last string
	for deadline := time.Now().Add(browserRecordingWait); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		res := j.tg.apiCall(http.MethodGet, r.route(), nil, j.key)
		last = j.tg.redact(res.String())
		if res.err != nil || res.status != http.StatusOK {
			continue
		}
		var v sandboxBrowserRecordingView
		if json.Unmarshal(res.body, &v) != nil || v.State != "finished" {
			continue
		}
		r.rec = v
		if v.Frames < 1 || v.Bytes < 1 || len(v.Segments) == 0 || v.PlayerURL == "" {
			t.Fatalf("the finished recording holds nothing: %+v", v)
		}
		t.Logf("recording: %d frames, %d bytes, %d segments, %d ms, truncated=%v",
			v.Frames, v.Bytes, len(v.Segments), v.DurationMS, v.Truncated)
		return
	}
	t.Fatalf("the recording did not finish within %s: %s", browserRecordingWait, last)
}

// timeline: the recording's events join the session's navigate actions.
func (r *browserRecording) timeline(t *testing.T) {
	j := r.b.j
	res := j.tg.apiCall(http.MethodGet, r.route()+"/timeline", nil, j.key)
	var tl struct {
		Events []struct {
			Type   string `json:"type"`
			Action *struct {
				Seq  int    `json:"seq"`
				Kind string `json:"kind"`
			} `json:"action"`
		} `json:"events"`
	}
	if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &tl) != nil {
		t.Fatalf("timeline: %s", j.tg.redact(res.String()))
	}
	navigates := 0
	for _, e := range tl.Events {
		if e.Type == "gap" {
			t.Errorf("the timeline has a gap: a segment could not be read")
		}
		if e.Action != nil && e.Action.Kind == "navigate" {
			navigates++
		}
	}
	if navigates == 0 {
		t.Errorf("no timeline event joins a navigate action (%d events): %s", len(tl.Events), tail(string(res.body), 500))
	}
}

// segmentAndPlayer: a segment downloads as the tar.gz it was stored as, and
// the replay page is HTML.
func (r *browserRecording) segmentAndPlayer(t *testing.T) {
	seg := r.b.download(t, r.rec.Segments[0].URL)
	if !bytes.HasPrefix(seg, []byte{0x1f, 0x8b}) {
		t.Errorf("segment %d is not gzip: %q", r.rec.Segments[0].N, tail(string(seg), 40))
	}
	if page := r.b.download(t, r.rec.PlayerURL); !bytes.Contains(bytes.ToLower(page), []byte("<html")) {
		t.Errorf("the replay page is not HTML: %s", tail(string(page), 200))
	}
}

func (r *browserRecording) cli(t *testing.T) {
	j := r.b.j
	out := j.tg.exec(t, j.key, "", time.Minute, "sandbox", "browser", "recordings", "get", j.id, "--json")
	if out.exit != 0 || !strings.Contains(string(out.stdout), j.id) {
		t.Errorf("gregale sandbox browser recordings get: exit %d %s", out.exit, out.problem())
	}
}

// delete removes the recording before its retention ends.
func (r *browserRecording) delete(t *testing.T) {
	j := r.b.j
	if res := j.tg.apiCall(http.MethodDelete, r.route(), nil, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("delete the recording: %s", j.tg.redact(res.String()))
	}
	res := j.tg.apiCall(http.MethodGet, r.route(), nil, j.key)
	if res.status != http.StatusNotFound || problemCode(res.body) != "browser_recording_not_found" {
		t.Errorf("the deleted recording still answers: %s", j.tg.redact(res.String()))
	}
}
