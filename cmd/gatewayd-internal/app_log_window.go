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
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	logWindowMaxDuration = time.Hour
	logWindowReadTimeout = 20 * time.Second
	logWindowMaxLines    = 500
	logWindowMaxFrames   = 4096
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
		h.readLogWindow(ctx, app.ID, ins, window, &out)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (h *AppLogsHandler) readLogWindow(ctx context.Context, appID string, ins state.Instance, window appLogWindow, out *logWindowReceipt) {
	scheduler, err := h.ScheddFor.ScheddForApp(ctx, appID)
	if err != nil {
		out.Reason = "upstream_unavailable"
		return
	}
	stream, err := scheduler.StreamAppLogs(ctx, appID, 1, window.start, false, ins.DeploymentID, "", "")
	if err != nil {
		out.Reason = "upstream_unavailable"
		return
	}
	collectLogWindow(stream, window, out)
}

func collectLogWindow(stream scheddgrpc.LogStream, window appLogWindow, out *logWindowReceipt) {
	observed := false
	for i := 0; i < logWindowMaxFrames; i++ {
		f, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			if out.Reason == "" {
				if observed {
					out.Complete, out.Reason = true, "retained_snapshot_read"
				} else {
					// An older scheduler can return other instances' EOFs
					// even when the target disappeared between lookup and replay.
					out.Reason = "target_coverage_unknown"
				}
			}
			return
		}
		if err != nil {
			out.Reason = "upstream_incomplete"
			return
		}
		id, err := uuid.Parse(f.InstanceID)
		if err != nil || id != window.instance {
			continue
		}
		observed = true
		if f.IsGap || f.WrittenAt.IsZero() {
			out.Reason = "target_log_gap"
			continue
		}
		if f.WrittenAt.Before(window.start) || !f.WrittenAt.Before(window.end) {
			continue
		}
		if len(out.Lines) == window.limit {
			out.Reason = "line_limit"
			return
		}
		level := strings.ToLower(f.Level)
		if !api.IsValidLogLevel(level) {
			level = "unknown"
		}
		msg := f.Line
		if len(msg) > logWindowMaxLineSize {
			msg = strings.ToValidUTF8(msg[:logWindowMaxLineSize], "")
			if out.Reason == "" {
				out.Reason = "line_shortened"
			}
		}
		out.Lines = append(out.Lines, logWindowLine{At: f.WrittenAt.UTC(), Level: level, Message: msg})
		out.Counts[level]++
	}
	out.Reason = "scan_limit"
}
