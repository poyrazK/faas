package sandboxes

// Browser session recordings (ADR-20261201081510 §5): record at create,
// and the read routes. agentd stores each segment in the artifact store as
// a tar.gz of its JPEG frames, events.jsonl and meta.json, encrypted to the
// recording's key when it has one (recording_keys.go); apid serves them, joins the events into one timeline with the session's
// actions, and serves a replay page that reads both.

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/browserrecording"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RecordingStore reads and deletes browser recordings; *agentstore.Store
// implements it.
type RecordingStore interface {
	BrowserRecording(ctx context.Context, accountID, sandboxID string) (agentstore.BrowserRecording, error)
	BrowserRecordingSegments(ctx context.Context, recordingID string) ([]agentstore.BrowserRecordingSegmentInfo, error)
	BrowserRecordings(ctx context.Context, accountID string, before agentstore.BrowserRecordingCursor, limit int) ([]agentstore.BrowserRecording, error)
	DeleteBrowserRecording(ctx context.Context, accountID, sandboxID string) error
	ListSandboxActions(ctx context.Context, accountID, sessionID string, before, limit int) ([]agentstore.SandboxActionSummary, error)
}

const (
	// browserRecordingsListMax bounds one page of GET /v1/browser-recordings.
	browserRecordingsListMax = 50
	// timelineEventsMax bounds one timeline, and timelineLineMax one event.
	timelineEventsMax = 50_000
	timelineLineMax   = 64 << 10
	// timelineActionsMax bounds the actions a timeline joins.
	timelineActionsMax = 10_000
)

// validRecord admits record for a browser or desktop session within the
// plan, where the operator turned recordings on (ADR-20261124075005
// amendment 7). It runs after validBrowser and validDesktop.
func (h *Handler) validRecord(acct state.Account, a *agentstore.SandboxAdmission, record bool) *api.Problem {
	switch {
	case !record:
		return nil
	case !h.BrowserRecording:
		return api.ErrSandboxUnsupported("record", "browser recordings are not available on this platform yet")
	case !a.Browser && a.Preset != api.SandboxPresetDesktop:
		return api.ErrValidation("record goes with browser: true or preset desktop")
	case api.SandboxBrowserRecordingMaxMB[acct.Plan.PlanIndex()] < 1:
		return api.ErrAgentLimit(acct.Plan, "SandboxBrowserRecordingMaxMB", 0, 1)
	}
	a.Record = true
	return h.applyRecordingKey(a)
}

func (h *Handler) recordingStore(w http.ResponseWriter) (RecordingStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	if !h.BrowserRecording {
		api.WriteProblem(w, api.ErrSandboxUnsupported("record", "browser recordings are not available on this platform yet"))
		return nil, false
	}
	store, ok := h.Store.(RecordingStore)
	if !ok || h.Files == nil {
		api.WriteProblem(w, api.ErrCapacity("browser recordings are unavailable on this control-plane host"))
		return nil, false
	}
	return store, true
}

func recordingNotFound() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeBrowserRecordingNotFound, "Recording not found",
		"the session has no recording: it was not created with record: true, or the recording expired or was deleted")
}

// recording reads the session's recording, writing the problem when there
// is none.
func (h *Handler) recording(w http.ResponseWriter, r *http.Request, acct state.Account) (RecordingStore, agentstore.BrowserRecording, bool) {
	store, ok := h.recordingStore(w)
	if !ok {
		return nil, agentstore.BrowserRecording{}, false
	}
	rec, err := store.BrowserRecording(r.Context(), acct.ID, r.PathValue("id"))
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, recordingNotFound())
		return nil, rec, false
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.get", err))
		return nil, rec, false
	}
	return store, rec, true
}

func recordingView(rec agentstore.BrowserRecording) api.SandboxBrowserRecording {
	out := api.SandboxBrowserRecording{SandboxID: rec.SandboxID, State: rec.State, Truncated: rec.Truncated, Bytes: rec.Bytes,
		Frames: rec.Frames, DurationMS: rec.DurationMS, StartedAt: rec.StartedAt,
		PlayerURL: "/v1/sandboxes/" + rec.SandboxID + "/recording/player"}
	if !rec.EndedAt.IsZero() {
		out.EndedAt = &rec.EndedAt
	}
	if !rec.ExpiresAt.IsZero() {
		out.ExpiresAt = &rec.ExpiresAt
	}
	return out
}

// GetRecording handles GET /v1/sandboxes/{id}/recording.
func (h *Handler) GetRecording(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, rec, ok := h.recording(w, r, acct)
	if !ok {
		return
	}
	segs, err := store.BrowserRecordingSegments(r.Context(), rec.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.get", err))
		return
	}
	out := recordingView(rec)
	out.Segments = make([]api.SandboxBrowserRecordingSegment, 0, len(segs))
	for _, g := range segs {
		out.Segments = append(out.Segments, api.SandboxBrowserRecordingSegment{N: g.N, StartMS: g.StartMS, EndMS: g.EndMS, Frames: g.Frames,
			Bytes: g.Bytes, URL: "/v1/sandboxes/" + rec.SandboxID + "/recording/segments/" + strconv.Itoa(g.N)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RecordingSegment handles GET /v1/sandboxes/{id}/recording/segments/{n}:
// the segment's tar.gz, decrypted.
func (h *Handler) RecordingSegment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 || n > agentstore.BrowserRecordingSegmentMax {
		api.WriteProblem(w, api.ErrValidation("n must be a segment number, from 1"))
		return
	}
	store, rec, ok := h.recording(w, r, acct)
	if !ok {
		return
	}
	segs, err := store.BrowserRecordingSegments(r.Context(), rec.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.segment", err))
		return
	}
	i := sort.Search(len(segs), func(i int) bool { return segs[i].N >= n })
	if i == len(segs) || segs[i].N != n {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeBrowserRecordingNotFound, "Segment not found",
			"the recording has no such stored segment"))
		return
	}
	reader := recordingReader{h: h, accountID: acct.ID, key: rec.Key}
	body, err := reader.open(r.Context(), segs[i])
	if err != nil {
		h.logWarn("sandboxes: read recording segment", r, err)
		api.WriteProblem(w, api.ErrCapacity("the recording segment could not be read"))
		return
	}
	defer func() { _ = body.Close() }()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(segs[i].Bytes, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = io.Copy(w, io.LimitReader(body, segs[i].Bytes))
}

// RecordingTimeline handles GET /v1/sandboxes/{id}/recording/timeline:
// every segment's events in order, each action joined to its row.
func (h *Handler) RecordingTimeline(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, rec, ok := h.recording(w, r, acct)
	if !ok {
		return
	}
	segs, err := store.BrowserRecordingSegments(r.Context(), rec.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.timeline", err))
		return
	}
	actions, err := store.ListSandboxActions(r.Context(), acct.ID, rec.SandboxID, 0, timelineActionsMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.timeline", err))
		return
	}
	byID := make(map[string]*api.SandboxBrowserRecordingEventAction, len(actions))
	for _, a := range actions {
		byID[a.ID] = &api.SandboxBrowserRecordingEventAction{Seq: a.Seq, Kind: a.Kind, State: a.State, ExitCode: a.ExitCode,
			ResultURL: "/v1/sandboxes/" + rec.SandboxID + "/actions/" + strconv.Itoa(a.Seq)}
	}
	reader := recordingReader{h: h, accountID: acct.ID, key: rec.Key}
	out := api.SandboxBrowserRecordingTimeline{Events: []api.SandboxBrowserRecordingEvent{}}
	for _, g := range segs {
		if len(out.Events) >= timelineEventsMax {
			break
		}
		events, err := reader.events(r.Context(), g)
		if err != nil {
			// One unreadable segment is a gap, not a lost timeline.
			h.logWarn("sandboxes: read recording segment events", r, err)
			out.Events = append(out.Events, api.SandboxBrowserRecordingEvent{T: g.StartMS, Type: "gap",
				Fields: map[string]any{"reason": "segment_unreadable", "segment": g.N, "end_ms": g.EndMS}})
			continue
		}
		for _, ev := range events {
			if id, _ := ev.Fields["action_id"].(string); id != "" {
				ev.Action = byID[id]
			}
			out.Events = append(out.Events, ev)
		}
	}
	if len(out.Events) > timelineEventsMax {
		out.Events = out.Events[:timelineEventsMax]
	}
	sort.SliceStable(out.Events, func(i, j int) bool { return out.Events[i].T < out.Events[j].T })
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// events reads a segment's events.jsonl; a line that is not an
// event is skipped.
func (r *recordingReader) events(ctx context.Context, g agentstore.BrowserRecordingSegmentInfo) ([]api.SandboxBrowserRecordingEvent, error) {
	body, err := r.open(ctx, g)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	gz, err := gzip.NewReader(io.LimitReader(body, g.Bytes))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if hdr.Name == "events.jsonl" && hdr.Typeflag == tar.TypeReg {
			return parseEvents(tr)
		}
	}
}

func parseEvents(r io.Reader) ([]api.SandboxBrowserRecordingEvent, error) {
	br := bufio.NewReaderSize(r, 4096)
	var out []api.SandboxBrowserRecordingEvent
	for len(out) < timelineEventsMax {
		line, err := readLine(br, timelineLineMax)
		if line != nil {
			if ev, ok := parseEvent(line); ok {
				out = append(out, ev)
			}
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// readLine reads one line; a line longer than max is skipped whole and
// read as nil.
func readLine(br *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	over := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !over {
			if len(line)+len(chunk) > max {
				over, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if over {
			return nil, err
		}
		return line, err
	}
}

func parseEvent(line []byte) (api.SandboxBrowserRecordingEvent, bool) {
	var fields map[string]any
	if json.Unmarshal(line, &fields) != nil {
		return api.SandboxBrowserRecordingEvent{}, false
	}
	t, _ := fields["t"].(float64)
	typ, _ := fields["type"].(string)
	if typ == "" {
		return api.SandboxBrowserRecordingEvent{}, false
	}
	delete(fields, "t")
	delete(fields, "type")
	if len(fields) == 0 {
		fields = nil
	}
	return api.SandboxBrowserRecordingEvent{T: int64(t), Type: typ, Fields: fields}, true
}

// RecordingPlayer handles GET /v1/sandboxes/{id}/recording/player: a
// self-contained replay page that reads the routes beside it.
func (h *Handler) RecordingPlayer(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, _, ok := h.recording(w, r, acct); !ok {
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; "+
		"img-src blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "private, no-cache")
	_, _ = w.Write(browserrecording.PlayerHTML())
}

// ListRecordings handles GET /v1/browser-recordings: newest first, before
// (an RFC 3339 time, a page's next) pages back.
func (h *Handler) ListRecordings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.recordingStore(w)
	if !ok {
		return
	}
	before, ok := recordingCursor(r.URL.Query().Get("before"))
	if !ok {
		api.WriteProblem(w, api.ErrValidation("before must be a page's next, or an RFC 3339 time"))
		return
	}
	rows, err := store.BrowserRecordings(r.Context(), acct.ID, before, browserRecordingsListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.list", err))
		return
	}
	out := api.SandboxBrowserRecordingList{Items: make([]api.SandboxBrowserRecording, 0, len(rows))}
	for _, rec := range rows {
		out.Items = append(out.Items, recordingView(rec))
	}
	if len(rows) == browserRecordingsListMax {
		last := rows[len(rows)-1]
		out.Next = last.StartedAt.UTC().Format(time.RFC3339Nano) + "," + last.ID
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// recordingCursor reads a list's before: a page's next, "<started_at>,<id>",
// or a bare RFC 3339 time.
func recordingCursor(v string) (agentstore.BrowserRecordingCursor, bool) {
	if v == "" {
		return agentstore.BrowserRecordingCursor{}, true
	}
	ts, id, _ := strings.Cut(v, ",")
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil || len(id) > 64 {
		return agentstore.BrowserRecordingCursor{}, false
	}
	return agentstore.BrowserRecordingCursor{StartedAt: t, ID: id}, true
}

// DeleteRecording handles DELETE /v1/sandboxes/{id}/recording: it goes at
// once from the API; agentd's sweep deletes its segments once the session
// has ended.
func (h *Handler) DeleteRecording(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.recordingStore(w)
	if !ok {
		return
	}
	id := r.PathValue("id")
	switch err := store.DeleteBrowserRecording(r.Context(), acct.ID, id); {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, recordingNotFound())
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.recording.delete", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.browser_recording.deleted", acct.ID, map[string]any{"sandbox_id": id})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) logWarn(msg string, r *http.Request, err error) {
	if h.Log != nil {
		h.Log.Warn(msg, "sandbox_id", r.PathValue("id"), "err", err)
	}
}
