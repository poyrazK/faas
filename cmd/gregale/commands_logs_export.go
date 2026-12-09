package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	runtimeExportServiceLimit = 20
	runtimeExportArchiveLimit = 64
	runtimeExportInputLimit   = 32 << 20
	runtimeExportStreamLimit  = 4 << 20
	runtimeExportRowLimit     = 10000
)

type runtimeExportClient interface {
	projectLogsClient
	parkedWindowLogsClient
}

type runtimeExportWindow struct{ since, until time.Time }

type runtimeExportLine struct {
	Type    string `json:"type"`
	Service string `json:"service"`
	App     string `json:"app"`
	api.LogEvent
	at time.Time
}

type runtimeExportGap struct {
	Source   string `json:"source"`
	Reason   string `json:"reason"`
	Instance string `json:"instance,omitempty"`
	Day      string `json:"utc_day,omitempty"`
	Through  string `json:"through,omitempty"`
}

type runtimeExportService struct {
	Service string             `json:"service"`
	App     string             `json:"app"`
	Rows    int                `json:"rows"`
	Status  string             `json:"status"`
	Gaps    []runtimeExportGap `json:"gaps,omitempty"`
}

type runtimeExportSummary struct {
	Type     string                 `json:"type"`
	Project  string                 `json:"project"`
	Since    time.Time              `json:"since"`
	Until    time.Time              `json:"until"`
	Status   string                 `json:"status"`
	Coverage string                 `json:"coverage"`
	Rows     int                    `json:"rows"`
	Services []runtimeExportService `json:"services"`
}

type runtimeExport struct {
	window   runtimeExportWindow
	rows     []runtimeExportLine
	seen     map[runtimeExportLine]struct{}
	bytes    int64
	archives int
}

func parseRuntimeExportWindow(since, until string, now time.Time) (runtimeExportWindow, error) {
	first, firstErr := time.Parse(time.RFC3339Nano, since)
	last, lastErr := time.Parse(time.RFC3339Nano, until)
	if firstErr != nil || lastErr != nil || !first.Before(last) || last.After(now) || last.Sub(first) > 24*time.Hour {
		return runtimeExportWindow{}, errors.New("use two RFC3339 timestamps, with --since before --until, ending no later than now and spanning at most 24 hours")
	}
	return runtimeExportWindow{since: first.UTC(), until: last.UTC()}, nil
}

// The legacy positional app slug "export" is valid. Only flags unique to a
// range export opt into the new verb (plain help still discovers that verb).
func isRuntimeExportCommand(args []string) bool {
	if len(args) == 0 || args[0] != "export" {
		return false
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		return true
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !strings.HasPrefix(arg, "-") {
			break
		}
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if name == "until" {
			return true
		}
		if !assigned {
			switch name {
			case "view", "deployment", "release", "source", "grep", "since", "level", "status", "route", "request", "trace", "limit", "instance", "date", "app", "project", "service":
				i++ // A value can itself be the literal string "--until".
			}
		}
	}
	return false
}

func cmdLogsExport(args []string) int {
	fs := newFlagSet("logs export", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	service := fs.String("service", "", "service names separated by commas")
	since := fs.String("since", "", "inclusive RFC3339 timestamp")
	until := fs.String("until", "", "exclusive RFC3339 timestamp")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if fs.NArg() != 0 || *project == "" || len(splitProjectLogServices(*service)) == 0 {
		return printErr("Invalid runtime log export target", errors.New("pass --project SLUG and --service NAME[,NAME...]"))
	}
	window, err := parseRuntimeExportWindow(*since, *until, time.Now())
	if err != nil {
		return printErr("Invalid runtime log export window", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	interruptible, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(interruptible, 90*time.Second)
	defer cancel()
	partial, err := runRuntimeExport(ctx, client, *project, splitProjectLogServices(*service), window, time.Now(), osStdout)
	if err != nil {
		if interruptible.Err() != nil {
			return 130
		}
		return printErr("Could not export runtime logs", err)
	}
	if interruptible.Err() != nil {
		return 130
	}
	if partial {
		_, _ = fmt.Fprintln(osStderr, "Runtime log export is partial; see the final NDJSON summary for affected services and sources.")
		return 3
	}
	return 0
}

func runtimeExportMembers(workloads []api.ProjectWorkloadResponse, names []string) ([]api.ProjectWorkloadResponse, error) {
	if len(names) == 0 || len(names) > runtimeExportServiceLimit {
		return nil, fmt.Errorf("select 1 to %d services", runtimeExportServiceLimit)
	}
	out := make([]api.ProjectWorkloadResponse, 0, len(names))
	selected := make(map[string]bool)
	for _, name := range names {
		if !api.ValidServiceName(api.ServiceDNSName(name)) {
			return nil, fmt.Errorf("invalid service name %q", name)
		}
		candidates := projectLogMembers(workloads, []string{name})
		var target api.ProjectWorkloadResponse
		for _, candidate := range candidates {
			if target.Slug != "" && target.Slug != candidate.Slug {
				return nil, fmt.Errorf("ambiguous service %q", name)
			}
			target = candidate
		}
		if target.Slug == "" {
			return nil, fmt.Errorf("service %q is not in the project", name)
		}
		if !selected[target.Slug] {
			out = append(out, target)
			selected[target.Slug] = true
		}
	}
	return out, nil
}

func runRuntimeExport(ctx context.Context, client runtimeExportClient, project string, services []string, window runtimeExportWindow, now time.Time, out io.Writer) (bool, error) {
	p, err := client.GetProject(ctx, project)
	if err != nil {
		return false, err
	}
	members, err := runtimeExportMembers(p.Workloads, services)
	if err != nil {
		return false, err
	}
	e := runtimeExport{window: window, seen: make(map[runtimeExportLine]struct{})}
	sum := runtimeExportSummary{
		Type: "summary", Project: project, Since: window.since, Until: window.until,
		Status: "no_detected_gaps", Coverage: "retained_sources_only",
	}
	for _, member := range members {
		res := runtimeExportService{App: member.Slug, Service: member.WorkloadName, Status: "no_detected_gaps"}
		e.service(ctx, client, &res, now)
		if len(res.Gaps) > 0 {
			res.Status = "partial"
			sum.Status = res.Status
		}
		sum.Services = append(sum.Services, res)
	}
	slices.SortStableFunc(e.rows, func(a, b runtimeExportLine) int {
		if n := a.at.Compare(b.at); n != 0 {
			return n
		}
		return strings.Compare(a.Service, b.Service)
	})
	enc := json.NewEncoder(out)
	for _, row := range e.rows {
		if err := enc.Encode(row); err != nil {
			return false, err
		}
	}
	sum.Rows = len(e.rows)
	return sum.Status == "partial", enc.Encode(sum)
}

func (e *runtimeExport) service(ctx context.Context, client runtimeExportClient, res *runtimeExportService, now time.Time) {
	// Inspect history before the live read; an instance that changes state
	// during the two reads can still yield rows from either source.
	historyCtx, stopHistory := context.WithTimeout(ctx, 12*time.Second)
	inst, err := client.ListInstancesWithHistory(historyCtx, res.App, true)
	stopHistory()
	if err != nil {
		res.Gaps = append(res.Gaps, runtimeExportGap{Source: "history", Reason: "history_unavailable"})
	}
	if len(inst) >= api.DefaultInstanceHistoryLimit || e.window.since.Before(now.AddDate(0, 0, -30)) {
		res.Gaps = append(res.Gaps, runtimeExportGap{Source: "history", Reason: "history_limit"})
	}
	live := runtimeExportGap{Source: "live"}
	if !e.canRead() || ctx.Err() != nil {
		live.Reason = e.limitReason(ctx)
		res.Gaps = append(res.Gaps, live)
		return
	}
	limitCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	body, liveErr := client.StreamAppLogs(limitCtx, res.App, "", false, api.LogFilter{Since: e.window.since.Format(time.RFC3339Nano), Until: e.window.until.Format(time.RFC3339Nano)})
	if liveErr == nil {
		live = e.read(limitCtx, res, live, body)
	} else {
		live.Reason = "read_failed"
		var problem *api.APIError
		if errors.As(liveErr, &problem) && problem.Problem.Status == 404 && problem.Problem.Title == "No running instance" {
			live.Reason = "no_running_instance"
		}
	}
	cancel()
	// The live snapshot attaches to a fresh set of replicas. Re-read history
	// so a replica that parked while a sibling kept serving isn't mistaken
	// for a replica covered by the successful live snapshot.
	historyCtx, stopHistory = context.WithTimeout(ctx, 12*time.Second)
	after, afterErr := client.ListInstancesWithHistory(historyCtx, res.App, true)
	stopHistory()
	if afterErr != nil {
		res.Gaps = append(res.Gaps, runtimeExportGap{Source: "history", Reason: "history_recheck_unavailable"})
	} else if len(after) >= api.DefaultInstanceHistoryLimit && len(inst) < api.DefaultInstanceHistoryLimit {
		res.Gaps = append(res.Gaps, runtimeExportGap{Source: "history", Reason: "history_limit"})
	}
	beforeByID := make(map[string]api.InstanceResponse, len(inst))
	afterByID := make(map[string]api.InstanceResponse, len(after))
	for _, instance := range inst {
		beforeByID[instance.ID] = instance
	}
	for _, instance := range after {
		afterByID[instance.ID] = instance
	}
	// Keep the original order for bounded reads, replace stale state with
	// current state, and retain IDs no longer returned by the history API.
	members := make([]api.InstanceResponse, 0, len(inst)+len(after))
	for _, instance := range inst {
		if latest, ok := afterByID[instance.ID]; ok {
			instance = latest
		}
		members = append(members, instance)
	}
	for _, instance := range after {
		if _, ok := beforeByID[instance.ID]; !ok {
			members = append(members, instance)
		}
	}

	today := now.UTC().Truncate(24 * time.Hour)
	archiveCandidate := false
	if live.Reason != "" && live.Reason != "no_running_instance" {
		res.Gaps = append(res.Gaps, live)
	}
	for _, instance := range members {
		if instance.ID == "" {
			res.Gaps = append(res.Gaps, runtimeExportGap{Source: "history", Reason: "invalid_instance"})
			continue
		}
		start, _ := time.Parse(time.RFC3339Nano, instance.StartedAt)
		parked, _ := time.Parse(time.RFC3339Nano, instance.ParkedAt)
		isLive := liveLogStates[instance.State] || instance.Resident
		forceArchive := afterErr != nil
		if before, wasListed := beforeByID[instance.ID]; afterErr == nil {
			_, stillListed := afterByID[instance.ID]
			wasLive := wasListed && (liveLogStates[before.State] || before.Resident)
			uncertain := !stillListed || (isLive && !wasLive)
			if uncertain && runtimeExportOverlaps(start, parked, isLive, e.window.since, e.window.until) {
				res.Gaps = append(res.Gaps, runtimeExportGap{Source: "history", Reason: "instance_changed_during_snapshot", Instance: instance.ID})
				forceArchive = true
			}
		}
		mustReadArchive := !isLive || live.Reason != "" || forceArchive
		for day := e.window.since.Truncate(24 * time.Hour); day.Before(e.window.until); day = day.Add(24 * time.Hour) {
			from := day
			if from.Before(e.window.since) {
				from = e.window.since
			}
			to := day.Add(24 * time.Hour)
			if to.After(e.window.until) {
				to = e.window.until
			}
			if (!mustReadArchive && day.Equal(today)) || !runtimeExportOverlaps(start, parked, isLive, from, to) {
				continue
			}
			archiveCandidate = true
			source := runtimeExportGap{Source: "archive", Instance: instance.ID, Day: day.Format("2006-01-02")}
			if e.archives >= runtimeExportArchiveLimit || !e.canRead() || ctx.Err() != nil {
				source.Reason = e.limitReason(ctx)
				res.Gaps = append(res.Gaps, source)
				return
			}
			e.archives++
			archiveCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			archive, err := client.StreamAppArchivedLogs(archiveCtx, res.App, api.ArchiveLogSelector{
				InstanceID: instance.ID, Date: source.Day,
				Since: from.Format(time.RFC3339Nano), Until: to.Format(time.RFC3339Nano),
			})
			if err == nil {
				source = e.read(archiveCtx, res, source, archive)
			} else {
				source.Reason = "read_failed"
			}
			cancel()
			if source.Reason != "" {
				res.Gaps = append(res.Gaps, source)
			} else if runtimeExportArchiveFlushUnverified(isLive, day, today, live.Reason) {
				source.Reason = "archive_flush_unverified"
				res.Gaps = append(res.Gaps, source)
			}
		}
	}
	if live.Reason == "no_running_instance" && !archiveCandidate {
		res.Gaps = append(res.Gaps, live)
	}
}

// archive_complete attests to a successful object read, not a final
// upload. Without a retirement receipt from storage, do not treat a parked
// replica's archive as fully flushed. A queued batch may span UTC days, so
// neither the instance's age nor its park date proves archive coverage.
func runtimeExportArchiveFlushUnverified(isLive bool, day, today time.Time, liveReason string) bool {
	if isLive {
		// A still-live replica can be absent from the snapshot (for
		// example while waking). Its current archive is not a substitute
		// for the missing live read.
		return day.Equal(today) && liveReason != ""
	}
	return true
}

func runtimeExportOverlaps(start, parked time.Time, isLive bool, from, to time.Time) bool {
	// Unknown endpoints are not a reason to skip a potential source.
	return (start.IsZero() || start.Before(to)) &&
		(isLive || parked.IsZero() || runtimeExportParkedUpper(parked).After(from))
}

func runtimeExportParkedUpper(parked time.Time) time.Time {
	if parked.IsZero() {
		return parked
	}
	if parked.Nanosecond() == 0 {
		// Older history APIs serialize RFC3339 seconds, truncating the
		// fractional part. This second might still contain runtime rows.
		return parked.Add(time.Second)
	}
	// A record exactly at retirement is possible at full precision.
	return parked.Add(time.Nanosecond)
}

func (e *runtimeExport) canRead() bool {
	return e.bytes < runtimeExportInputLimit && len(e.rows) < runtimeExportRowLimit
}

func (e *runtimeExport) limitReason(ctx context.Context) string {
	switch {
	case ctx.Err() != nil:
		return "deadline_or_cancelled"
	case len(e.rows) >= runtimeExportRowLimit:
		return "row_limit"
	case e.bytes >= runtimeExportInputLimit:
		return "input_limit"
	default:
		return "archive_request_limit"
	}
}

func (e *runtimeExport) read(ctx context.Context, res *runtimeExportService, source runtimeExportGap, body io.ReadCloser) runtimeExportGap {
	defer func() { _ = body.Close() }()
	maxRead := min(int64(runtimeExportStreamLimit), runtimeExportInputLimit-e.bytes)
	raw, err := io.ReadAll(io.LimitReader(body, maxRead+1))
	e.bytes += int64(len(raw))
	if int64(len(raw)) > maxRead {
		raw = raw[:maxRead]
		if source.Source == "archive" {
			source.Reason = "archive_stream_byte_limit"
		} else {
			source.Reason = "stream_byte_limit"
		}
	} else if err != nil || ctx.Err() != nil {
		source.Reason = "interrupted_stream"
	}
	dec := api.NewDecoder(bytes.NewReader(raw))
	ended := false
	noRunning := false
	logFrameSeen := false
	parkedEnd := false
	setReason := func(reason string) {
		if source.Reason == "" {
			source.Reason = reason
		}
	}
	for event := range dec.Events() {
		if ended {
			setReason("unexpected_event_after_end")
			continue
		}
		switch event.Event {
		case "log":
			logFrameSeen = true
			var line api.LogEvent
			err := json.Unmarshal([]byte(event.Data), &line)
			at, atErr := time.Parse(time.RFC3339Nano, line.WrittenAt)
			if err != nil || atErr != nil || line.InstanceID == "" || (source.Instance != "" && line.InstanceID != source.Instance) {
				setReason("invalid_log_record")
				continue
			}
			if at.Before(e.window.since) || !at.Before(e.window.until) {
				continue
			}
			line.WrittenAt = at.UTC().Format(time.RFC3339Nano)
			row := runtimeExportLine{Type: "log", Service: res.Service, App: res.App, LogEvent: line, at: at.UTC()}
			if _, seen := e.seen[row]; seen {
				continue
			}
			if len(e.rows) >= runtimeExportRowLimit {
				setReason("row_limit")
				continue
			}
			e.seen[row] = struct{}{}
			e.rows = append(e.rows, row)
			res.Rows++
		case "gap":
			var gap api.LogGapEvent
			if json.Unmarshal([]byte(event.Data), &gap) == nil {
				if at, err := time.Parse(time.RFC3339Nano, gap.GapToWrittenAt); err == nil {
					previous, _ := time.Parse(time.RFC3339Nano, source.Through)
					if at.After(previous) {
						source.Through = at.UTC().Format(time.RFC3339Nano)
					}
				}
			}
			setReason("log_gap")
		case "error":
			setReason("upstream_error")
		case "degraded":
			if source.Source == "live" && isNoRunningInstanceLogs(event.Data) {
				noRunning = true
			} else {
				setReason("upstream_degraded")
			}
		case "end":
			ended = true
			var terminal struct {
				Reason string `json:"reason"`
			}
			if json.Unmarshal([]byte(event.Data), &terminal) != nil {
				setReason("invalid_terminal_frame")
			} else if source.Source == "live" && terminal.Reason == "not_found" && noRunning && !logFrameSeen {
				parkedEnd = true
			} else if source.Source == "archive" && terminal.Reason == "archive_missing" {
				setReason("archive_missing")
			} else if (source.Source == "archive" && terminal.Reason != "archive_complete") ||
				(source.Source == "live" && terminal.Reason != "") {
				setReason("incomplete_terminal_frame")
			}
		}
	}
	if err := <-dec.Errors(); err != nil && !errors.Is(err, io.EOF) {
		setReason("invalid_stream")
	}
	if !ended {
		setReason("missing_terminal_frame")
	} else if parkedEnd {
		setReason("no_running_instance")
	} else if noRunning {
		setReason("incomplete_terminal_frame")
	}
	return source
}
