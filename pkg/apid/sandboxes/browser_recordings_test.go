// adr: 20261201081510 §5 — record goes with a browser session where
// recordings are on; a recording serves its stored segments as they are,
// a timeline that joins each action to its row, a replay page, a list
// newest first, and deletes at once.
package sandboxes_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func (f *fakeStore) BrowserRecording(_ context.Context, accountID, sandboxID string) (agentstore.BrowserRecording, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.recordings[sandboxID]
	if !ok || accountID != account {
		return agentstore.BrowserRecording{}, agentstore.ErrNotFound
	}
	return rec, nil
}

func (f *fakeStore) BrowserRecordingSegments(_ context.Context, recordingID string) ([]agentstore.BrowserRecordingSegmentInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recordingSegs[recordingID], nil
}

func (f *fakeStore) BrowserRecordings(_ context.Context, accountID string, before agentstore.BrowserRecordingCursor, limit int) ([]agentstore.BrowserRecording, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	newer := func(a agentstore.BrowserRecording, t time.Time, id string) bool {
		return a.StartedAt.After(t) || (a.StartedAt.Equal(t) && a.ID > id)
	}
	var out []agentstore.BrowserRecording
	for _, rec := range f.recordings {
		if accountID == account && (before.StartedAt.IsZero() || newer(agentstore.BrowserRecording{StartedAt: before.StartedAt, ID: before.ID}, rec.StartedAt, rec.ID)) {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool { return newer(out[i], out[j].StartedAt, out[j].ID) })
	return out[:min(limit, len(out))], nil
}

func (f *fakeStore) DeleteBrowserRecording(_ context.Context, accountID, sandboxID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.recordings[sandboxID]; !ok || accountID != account {
		return agentstore.ErrNotFound
	}
	delete(f.recordings, sandboxID)
	return nil
}

func TestCreateWithRecord(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	var p api.Problem
	body := `{"preset":"codex","browser":true,"record":true}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("recordings switched off = %d %q", code, p.Code)
	}
	f.h.BrowserRecording = true
	if _ = f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","record":true}`, "", &p); p.Code != api.CodeValidation {
		t.Fatalf("record without browser = %q", p.Code)
	}
	if _, code := f.create(t, pro(), body); code != http.StatusCreated || !f.store.admitted.Record {
		t.Fatalf("record = %d, admitted %+v", code, f.store.admitted)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true}`); code != http.StatusCreated || f.store.admitted.Record {
		t.Fatalf("a session without record = %d, admitted %+v", code, f.store.admitted)
	}
}

// adr: 20261124075005 amendment 7 — a desktop session records like a
// browser session.
func TestCreateDesktopWithRecord(t *testing.T) {
	f := newFixture(t)
	f.h.DesktopBase, f.h.BrowserRecording = true, true
	if _, code := f.create(t, pro(), `{"preset":"desktop","record":true}`); code != http.StatusCreated ||
		!f.store.admitted.Record || f.store.admitted.DesktopResolution == "" {
		t.Fatalf("desktop record = %d, admitted %+v", code, f.store.admitted)
	}
	var p api.Problem
	free := pro()
	free.Plan = api.PlanFree
	if _ = f.call(t, f.h.Create, free, http.MethodPost, "/v1/sandboxes", `{"preset":"desktop","record":true}`, "", &p); p.Code == "" {
		t.Fatal("a Free desktop recording was admitted")
	}
}

// segment is a recording segment as the guest archives it.
func segment(t *testing.T, events string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range []struct{ name, body string }{
		{"0000000500.jpg", "\xff\xd8\xff\xe0 jpeg"},
		{"events.jsonl", events},
		{"meta.json", `{"n":1}`},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func recordingFixture(t *testing.T) (*fixture, []byte) {
	t.Helper()
	f := newFixture(t)
	f.h.Browser, f.h.BrowserRecording = true, true
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	f.store.apiActions = []fakeAPIAction{{session: "sbx", kind: "click", seq: 1}}
	seg := segment(t, `{"t":900,"type":"navigate","url":"https://example.com/"}`+"\n"+
		"not json\n"+
		`{"t":500,"type":"action","action_id":"act-sbx-1","kind":"click"}`+"\n"+
		`{"t":700,"type":"action_end","action_id":"act-unknown"}`+"\n")
	key := agentstore.BrowserRecordingSegmentKey(account, "sbx", 1)
	if err := files.Put(context.Background(), key, bytes.NewReader(seg)); err != nil {
		t.Fatal(err)
	}
	started := f.now.Add(-time.Hour)
	f.store.recordings = map[string]agentstore.BrowserRecording{
		"sbx": {ID: "rec-1", SandboxID: "sbx", State: "finished", Bytes: int64(len(seg)), Frames: 1, DurationMS: 10_000,
			StartedAt: started, EndedAt: started.Add(time.Minute), ExpiresAt: started.Add(30 * 24 * time.Hour)},
		"sbx-old": {ID: "rec-0", SandboxID: "sbx-old", State: "recording", StartedAt: started.Add(-time.Hour)},
	}
	f.store.recordingSegs = map[string][]agentstore.BrowserRecordingSegmentInfo{
		"rec-1": {{N: 1, Bytes: int64(len(seg)), EndMS: 10_000, Frames: 1, StorageKey: key}},
	}
	return f, seg
}

func TestGetRecording(t *testing.T) {
	f, seg := recordingFixture(t)
	var rec api.SandboxBrowserRecording
	if code := f.call(t, f.h.GetRecording, pro(), http.MethodGet, "", "", "sbx", &rec); code != http.StatusOK {
		t.Fatalf("get = %d", code)
	}
	if rec.SandboxID != "sbx" || rec.State != "finished" || rec.PlayerURL != "/v1/sandboxes/sbx/recording/player" ||
		rec.EndedAt == nil || rec.ExpiresAt == nil || len(rec.Segments) != 1 ||
		rec.Segments[0] != (api.SandboxBrowserRecordingSegment{N: 1, EndMS: 10_000, Frames: 1, Bytes: int64(len(seg)),
			URL: "/v1/sandboxes/sbx/recording/segments/1"}) {
		t.Fatalf("recording %+v", rec)
	}
	var live api.SandboxBrowserRecording
	if code := f.call(t, f.h.GetRecording, pro(), http.MethodGet, "", "", "sbx-old", &live); code != http.StatusOK ||
		live.EndedAt != nil || live.ExpiresAt != nil || len(live.Segments) != 0 {
		t.Fatalf("a recording still recording = %d %+v", code, live)
	}
	var p api.Problem
	if code := f.call(t, f.h.GetRecording, pro(), http.MethodGet, "", "", "sbx-none", &p); code != http.StatusNotFound ||
		p.Code != api.CodeBrowserRecordingNotFound {
		t.Fatalf("no recording = %d %q", code, p.Code)
	}
	f.h.BrowserRecording = false
	if _ = f.call(t, f.h.GetRecording, pro(), http.MethodGet, "", "", "sbx", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("recordings switched off = %q", p.Code)
	}
}

func TestRecordingSegment(t *testing.T) {
	f, seg := recordingFixture(t)
	get := func(n string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/recording/segments/"+n, nil)
		r.SetPathValue("id", "sbx")
		r.SetPathValue("n", n)
		w := httptest.NewRecorder()
		f.h.RecordingSegment(w, r, pro())
		return w
	}
	if w := get("1"); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/gzip" || !bytes.Equal(w.Body.Bytes(), seg) {
		t.Fatalf("segment = %d %q, %d bytes", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
	for n, want := range map[string]int{"2": http.StatusNotFound, "0": http.StatusBadRequest, "x": http.StatusBadRequest,
		"1000000": http.StatusBadRequest} {
		if w := get(n); w.Code != want {
			t.Errorf("segment %s = %d, want %d", n, w.Code, want)
		}
	}
}

func TestRecordingTimeline(t *testing.T) {
	f, _ := recordingFixture(t)
	var tl api.SandboxBrowserRecordingTimeline
	if code := f.call(t, f.h.RecordingTimeline, pro(), http.MethodGet, "", "", "sbx", &tl); code != http.StatusOK {
		t.Fatalf("timeline = %d", code)
	}
	if len(tl.Events) != 3 {
		t.Fatalf("events %+v", tl.Events)
	}
	act, unknown, nav := tl.Events[0], tl.Events[1], tl.Events[2]
	if act.T != 500 || act.Type != "action" || act.Action == nil || act.Action.Seq != 1 || act.Action.Kind != "click" ||
		act.Action.ResultURL != "/v1/sandboxes/sbx/actions/1" {
		t.Fatalf("the action, in order and joined to its row: %+v %+v", act, act.Action)
	}
	if unknown.T != 700 || unknown.Action != nil {
		t.Fatalf("an action without a row is not joined: %+v", unknown)
	}
	if nav.T != 900 || nav.Type != "navigate" || nav.Fields["url"] != "https://example.com/" || nav.Action != nil {
		t.Fatalf("navigate %+v", nav)
	}
}

func TestRecordingPlayer(t *testing.T) {
	f, _ := recordingFixture(t)
	r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/sbx/recording/player", nil)
	r.SetPathValue("id", "sbx")
	w := httptest.NewRecorder()
	f.h.RecordingPlayer(w, r, pro())
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") ||
		!strings.Contains(strings.ToLower(w.Body.String()), "<html") {
		t.Fatalf("player = %d %v", w.Code, w.Header())
	}
	if code := f.call(t, f.h.RecordingPlayer, pro(), http.MethodGet, "", "", "sbx-none", nil); code != http.StatusNotFound {
		t.Fatalf("player without a recording = %d", code)
	}
}

func TestListAndDeleteRecordings(t *testing.T) {
	f, _ := recordingFixture(t)
	var list api.SandboxBrowserRecordingList
	if code := f.call(t, f.h.ListRecordings, pro(), http.MethodGet, "/v1/browser-recordings", "", "", &list); code != http.StatusOK ||
		len(list.Items) != 2 || list.Items[0].SandboxID != "sbx" || list.Items[1].SandboxID != "sbx-old" || list.Next != "" {
		t.Fatalf("list = %d %+v", code, list)
	}
	for i := range 60 {
		id := fmt.Sprintf("sbx-p%02d", i)
		f.store.recordings[id] = agentstore.BrowserRecording{ID: "rec-" + id, SandboxID: id, StartedAt: f.now.Add(-3 * time.Hour)}
	}
	list = api.SandboxBrowserRecordingList{}
	if _ = f.call(t, f.h.ListRecordings, pro(), http.MethodGet, "/v1/browser-recordings", "", "", &list); len(list.Items) != 50 || list.Next == "" {
		t.Fatalf("a full page = %d items, next %q", len(list.Items), list.Next)
	}
	next := list.Next
	list = api.SandboxBrowserRecordingList{}
	if _ = f.call(t, f.h.ListRecordings, pro(), http.MethodGet, "/v1/browser-recordings?before="+next, "", "", &list); len(list.Items) != 12 ||
		list.Next != "" {
		t.Fatalf("the next page = %d items, next %q", len(list.Items), list.Next)
	}
	if code := f.call(t, f.h.ListRecordings, pro(), http.MethodGet, "/v1/browser-recordings?before=yesterday", "", "", nil); code != http.StatusBadRequest {
		t.Fatalf("a bad before = %d", code)
	}
	if code := f.call(t, f.h.DeleteRecording, pro(), http.MethodDelete, "", "", "sbx", nil); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	var p api.Problem
	if code := f.call(t, f.h.DeleteRecording, pro(), http.MethodDelete, "", "", "sbx", &p); code != http.StatusNotFound ||
		p.Code != api.CodeBrowserRecordingNotFound {
		t.Fatalf("delete again = %d %q", code, p.Code)
	}
	if f.audits[len(f.audits)-1] != "sandbox.browser_recording.deleted" {
		t.Fatalf("audits %v", f.audits)
	}
}

// adr: 20261201081510 §5 — one unreadable segment is a gap in the
// timeline, and an event line too long to read is skipped.
func TestRecordingTimelineSurvivesBadSegments(t *testing.T) {
	f, seg := recordingFixture(t)
	long := `{"t":800,"type":"tabs","tabs":"` + strings.Repeat("x", 70<<10) + `"}`
	seg2 := segment(t, long+"\n"+`{"t":10500,"type":"navigate","url":"https://example.com/2"}`+"\n")
	key2 := agentstore.BrowserRecordingSegmentKey(account, "sbx", 2)
	if err := f.h.Files.Put(context.Background(), key2, bytes.NewReader(seg2)); err != nil {
		t.Fatal(err)
	}
	f.store.recordingSegs["rec-1"] = append(f.store.recordingSegs["rec-1"],
		agentstore.BrowserRecordingSegmentInfo{N: 2, Bytes: int64(len(seg2)), StartMS: 10_000, EndMS: 20_000, StorageKey: key2},
		agentstore.BrowserRecordingSegmentInfo{N: 3, Bytes: int64(len(seg)), StartMS: 20_000, EndMS: 30_000, StorageKey: "gone"})
	var tl api.SandboxBrowserRecordingTimeline
	if code := f.call(t, f.h.RecordingTimeline, pro(), http.MethodGet, "", "", "sbx", &tl); code != http.StatusOK {
		t.Fatalf("timeline = %d", code)
	}
	var types []string
	for _, ev := range tl.Events {
		types = append(types, ev.Type)
	}
	if got := strings.Join(types, ","); got != "action,action_end,navigate,navigate,gap" {
		t.Fatalf("events %s", got)
	}
	if gap := tl.Events[4]; gap.T != 20_000 || gap.Fields["reason"] != "segment_unreadable" {
		t.Fatalf("gap %+v", gap)
	}
}
