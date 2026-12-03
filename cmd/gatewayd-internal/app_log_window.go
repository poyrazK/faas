package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

const (
	logWindowMaxDuration = time.Hour
	logWindowReadTimeout = 20 * time.Second
	logWindowMaxLines    = 500
	logWindowMaxFrames   = wire.LogWindowMaxFrames
	logWindowMaxLineSize = 4096
)

type appLogWindow struct {
	instance   uuid.UUID
	start, end time.Time
	limit      int
}

func parseAppLogWindow(r *http.Request, now time.Time) (appLogWindow, bool) {
	q := r.URL.Query()
	for name, values := range q {
		switch name {
		case "window", "instance", "start", "end", "limit":
			if len(values) != 1 || values[0] == "" {
				return appLogWindow{}, false
			}
		default:
			return appLogWindow{}, false
		}
	}
	id, idErr := uuid.Parse(q.Get("instance"))
	start, startErr := time.Parse(time.RFC3339Nano, q.Get("start"))
	end, endErr := time.Parse(time.RFC3339Nano, q.Get("end"))
	limit := logWindowMaxLines
	var limitErr error
	if q.Has("limit") {
		limit, limitErr = strconv.Atoi(q.Get("limit"))
	}
	if q.Get("window") != "1" || idErr != nil || id == uuid.Nil ||
		startErr != nil || endErr != nil || !start.Before(end) || end.After(now) ||
		end.Sub(start) > logWindowMaxDuration || limitErr != nil || limit < 1 || limit > logWindowMaxLines {
		return appLogWindow{}, false
	}
	return appLogWindow{instance: id, start: start.UTC(), end: end.UTC(), limit: limit}, true
}

type logWindowLine struct {
	At      time.Time `json:"written_at"`
	Level   string    `json:"level"`
	Message string    `json:"line"`
}

type logWindowReceipt struct {
	InstanceID string          `json:"instance_id"`
	Source     string          `json:"source"`
	Start      time.Time       `json:"start"`
	End        time.Time       `json:"end"`
	Limit      int             `json:"limit"`
	Complete   bool            `json:"complete"`
	Reason     string          `json:"reason"`
	Lines      []logWindowLine `json:"lines"`
	Counts     map[string]int  `json:"severity_counts"`
}

func newLogWindowReceipt(window appLogWindow) logWindowReceipt {
	return logWindowReceipt{InstanceID: window.instance.String(), Source: "retained_live_ring",
		Start: window.start, End: window.end, Limit: window.limit,
		Lines: []logWindowLine{}, Counts: map[string]int{"error": 0, "warn": 0, "info": 0, "unknown": 0}}
}

func (h *AppLogsHandler) window(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) {
	window, ok := parseAppLogWindow(r, time.Now())
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid log window",
			"provide one instance UUID, past RFC3339 start/end within one hour, and optional limit (1–500); window=1 cannot be combined with other log modes"))
		return
	}
	app, ok := h.Auth.LoadApp(w, r, acct, slug)
	if !ok {
		return
	}
	ctx, release, ok := admitPlatformTraffic(r.Context(), w, r, h.Traffic, w.Header(), acct.ID, app.ID)
	if !ok {
		return
	}
	defer release()
	slot, ok := h.Streams.admit(w, acct)
	if !ok {
		return
	}
	defer slot()
	ctx, cancel := context.WithTimeout(ctx, logWindowReadTimeout)
	defer cancel()
	ins, err := h.Store.InstanceByID(ctx, window.instance.String())
	if errors.Is(err, state.ErrNotFound) || (err == nil && ins.AppID != app.ID) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such instance for this app"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrAppLogsUnavailable())
		return
	}
	out := newLogWindowReceipt(window)
	switch {
	case !state.IsLive(ins.State) || ins.NodeID == "":
		out.Reason = "instance_not_live"
	default:
		h.readLogWindow(ctx, ins, window, &out)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// Use the same per-node vmmd transport as job task logs. This is a
// single authorized instance lookup, not the app-wide scheduler fanout.
func (h *AppLogsHandler) readLogWindow(ctx context.Context, ins state.Instance, window appLogWindow, out *logWindowReceipt) {
	if h.WindowNodes == nil {
		out.Reason = "upstream_unavailable"
		return
	}
	client, closer, ok := h.WindowNodes.ClientFor(ctx, ins.NodeID)
	if !ok {
		out.Reason = "upstream_unavailable"
		return
	}
	defer func() { _ = closer.Close() }()
	// A time-only cursor avoids a sequence replay gap caused by unrelated
	// eviction before the requested start.
	ctx = metadata.AppendToOutgoingContext(ctx, wire.LogWindowEndMetadata, window.end.Format(time.RFC3339Nano))
	stream, err := client.Logs(ctx, &vmmdpb.LogsRequest{
		Instance: ins.ID, SinceWrittenAt: timestamppb.New(window.start), Follow: proto.Bool(false),
	})
	if err != nil {
		out.Reason = logWindowStreamError(err)
		return
	}
	headers, err := stream.Header()
	if err != nil {
		out.Reason = logWindowStreamError(err)
		return
	}
	if profiles := headers.Get(wire.LogWindowProfileMetadata); len(profiles) != 1 || profiles[0] != wire.LogWindowProfile {
		// Some transports deliver the initial RPC error only on Recv. Preserve
		// it instead of labelling an absent ring as a version problem.
		if _, err := stream.Recv(); err != nil && !errors.Is(err, io.EOF) {
			out.Reason = logWindowStreamError(err)
		} else {
			out.Reason = "upstream_window_unsupported"
		}
		return
	}
	collectLogWindow(stream, window, out)
}

type logWindowStream interface {
	Recv() (*vmmdpb.LogsResponse, error)
}

func logWindowStreamError(err error) string {
	if status.Code(err) == codes.NotFound {
		return "target_coverage_unknown"
	}
	return "upstream_incomplete"
}

func collectLogWindow(stream logWindowStream, window appLogWindow, out *logWindowReceipt) {
	for i := 0; i < logWindowMaxFrames; i++ {
		f, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			// A clean completion is authoritative even for an empty ring:
			// vmmd returns NotFound if this particular ring is absent.
			if out.Reason == "" {
				out.Complete, out.Reason = true, "retained_snapshot_read"
			}
			return
		}
		if err != nil {
			out.Reason = logWindowStreamError(err)
			return
		}
		if f.GetIsGap() || !f.GetWrittenAt().IsValid() {
			switch f.GetGapReason() {
			case "ring_coverage_unknown", "window_not_closed", "allowance_dropped", "allowance_coverage_unknown", "worker_scan_limit":
				out.Reason = f.GetGapReason()
			default:
				out.Reason = "target_log_gap"
			}
			continue
		}
		at := f.GetWrittenAt().AsTime()
		if at.Before(window.start) || !at.Before(window.end) {
			continue
		}
		if len(out.Lines) == window.limit {
			if out.Reason == "" {
				out.Reason = "line_limit"
			}
			return
		}
		level := strings.ToLower(f.GetLevel())
		if !api.IsValidLogLevel(level) {
			level = "unknown"
		}
		msg := f.GetLine()
		if len(msg) > logWindowMaxLineSize {
			msg = strings.ToValidUTF8(msg[:logWindowMaxLineSize], "")
			if out.Reason == "" {
				out.Reason = "line_shortened"
			}
		}
		out.Lines = append(out.Lines, logWindowLine{At: at.UTC(), Level: level, Message: msg})
		out.Counts[level]++
	}
	out.Reason = "scan_limit"
}
