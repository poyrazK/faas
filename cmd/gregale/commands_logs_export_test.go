package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type runtimeExportFixture struct {
	live, archive map[string]string
	instances     map[string][]api.InstanceResponse
	reads         []string
	liveSince     string
	after         map[string][]api.InstanceResponse
	liveRead      map[string]bool
}

func (f *runtimeExportFixture) GetProject(context.Context, string) (api.ProjectResponse, error) {
	workloads := []api.ProjectWorkloadResponse{
		{Slug: "app-api", WorkloadName: "api", Status: "running"},
		{Slug: "app-billing", WorkloadName: "billing", Status: "running"},
		{Slug: "app-web", WorkloadName: "web", Status: "running"},
	}
	return api.ProjectResponse{Workloads: workloads}, nil
}

func (f *runtimeExportFixture) ListInstancesWithHistory(_ context.Context, slug string, history bool) ([]api.InstanceResponse, error) {
	if !history {
		return nil, fmt.Errorf("expected history")
	}
	if later, ok := f.after[slug]; ok && f.liveRead[slug] {
		return later, nil
	}
	return f.instances[slug], nil
}

func (f *runtimeExportFixture) StreamAppLogs(_ context.Context, slug, deployment string, follow bool, filter api.LogFilter) (io.ReadCloser, error) {
	if follow || deployment != "" {
		return nil, fmt.Errorf("expected one snapshot")
	}
	if f.liveRead == nil {
		f.liveRead = make(map[string]bool)
	}
	f.liveRead[slug] = true
	f.liveSince = filter.Since
	f.reads = append(f.reads, slug)
	return io.NopCloser(strings.NewReader(f.live[slug])), nil
}

func (f *runtimeExportFixture) StreamAppArchivedLogs(_ context.Context, slug string, s api.ArchiveLogSelector) (io.ReadCloser, error) {
	k := slug + "/" + s.InstanceID + "/" + s.Date
	f.reads = append(f.reads, k)
	return io.NopCloser(strings.NewReader(f.archive[k])), nil
}

func runtimeExportTestFrame(instance, at, line string, seq int64) string {
	b, _ := json.Marshal(api.LogEvent{InstanceID: instance, WrittenAt: at, Line: line, Seq: seq})
	return fmt.Sprintf("event: log\ndata: %s\n\n", b)
}

func TestRuntimeExportHalfOpenAcrossSelectedServices(t *testing.T) {
	const day = "2026-12-08"
	start := day + "T12:00:00Z"
	stop := day + "T12:15:00Z"
	now, _ := time.Parse(time.RFC3339, "2026-12-09T10:00:00Z")
	win, err := parseRuntimeExportWindow(start, stop, now)
	if err != nil {
		t.Fatal(err)
	}
	parked := "event: degraded\ndata: {\"code\":\"not_found\"}\n\nevent: end\ndata: {\"reason\":\"not_found\"}\n\n"
	f := runtimeExportFixture{
		live: map[string]string{
			"app-api": runtimeExportTestFrame("ia", day+"T11:59:59Z", "before", 1) +
				runtimeExportTestFrame("ia", start, "start-inclusive", 2) +
				runtimeExportTestFrame("ia", stop, "end-exclusive", 3) + "event: end\ndata: {}\n\n",
			"app-billing": parked,
		},
		archive: map[string]string{
			"app-api/ia/" + day:     runtimeExportTestFrame("ia", start, "start-inclusive", 2) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n",
			"app-billing/ib/" + day: runtimeExportTestFrame("ib", day+"T12:14:59.999Z", "retained-billing", 4) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n",
		},
		instances: map[string][]api.InstanceResponse{
			"app-api":     {{ID: "ia", State: "running", StartedAt: day + "T11:00:00Z"}},
			"app-billing": {{ID: "ib", State: "parked", StartedAt: day + "T11:00:00Z", ParkedAt: "2026-12-09T00:02:00Z"}},
		},
	}
	var artifact bytes.Buffer
	partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api", "billing"}, win, now, &artifact)
	if err != nil || !partial {
		t.Fatalf("partial=%t err=%v: %s", partial, err, &artifact)
	}
	res := artifact.String()
	lines := strings.Split(strings.TrimSpace(res), "\n")
	if len(lines) != 3 || strings.Count(res, "start-inclusive") != 1 ||
		!strings.Contains(lines[0], "start-inclusive") || !strings.Contains(lines[1], "retained-billing") ||
		strings.Contains(res, "end-exclusive") || strings.Contains(res, "before") || !strings.Contains(lines[2], "archive_flush_unverified") ||
		strings.Contains(strings.Join(f.reads, ","), "app-web") || f.liveSince != start {
		t.Fatalf("unexpected artifact/read targets: %s %v", res, f.reads)
	}
}

func TestRuntimeExportRetainsLinesAndReportsMissingTerminal(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-12-08T13:00:00Z")
	win, _ := parseRuntimeExportWindow("2026-12-08T12:00:00Z", "2026-12-08T12:15:00Z", now)
	f := runtimeExportFixture{
		live:    map[string]string{"app-api": runtimeExportTestFrame("ia", "2026-12-08T12:05:00Z", "captured", 2)},
		archive: map[string]string{"app-api/ia/2026-12-08": "event: end\ndata: {\"reason\":\"archive_missing\"}\n\n"},
		instances: map[string][]api.InstanceResponse{
			"app-api": {{ID: "ia", State: "running", StartedAt: "2026-12-08T11:00:00Z"}},
		},
	}
	var artifact bytes.Buffer
	partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api"}, win, now, &artifact)
	if err != nil || !partial || !strings.Contains(artifact.String(), "captured") ||
		!strings.Contains(artifact.String(), "missing_terminal_frame") || !strings.Contains(artifact.String(), "archive_missing") {
		t.Fatalf("partial=%t err=%v: %s", partial, err, artifact.String())
	}
}

func TestRuntimeExportUnknownServiceDoesNotSilentlyExportSubset(t *testing.T) {
	f := runtimeExportFixture{}
	_, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api", "typo"}, runtimeExportWindow{}, time.Now(), io.Discard)
	if err == nil || len(f.reads) != 0 {
		t.Fatalf("err=%v reads=%v", err, f.reads)
	}
}

func TestRuntimeExportWindowValidation(t *testing.T) {
	now, _ := time.Parse(time.RFC3339, "2026-12-08T13:00:00Z")
	for _, args := range [][2]string{
		{"15m", "2026-12-08T12:15:00Z"},
		{"2026-12-08T12:15:00Z", "2026-12-08T12:15:00Z"},
		{"2026-12-08T12:15:00Z", "2026-12-08T13:01:00Z"},
		{"2026-12-07T12:14:59Z", "2026-12-08T12:15:00Z"},
	} {
		if _, err := parseRuntimeExportWindow(args[0], args[1], now); err == nil {
			t.Errorf("accepted invalid window %v", args)
		}
	}
	win, err := parseRuntimeExportWindow("2026-12-08T15:00:00+03:00", "2026-12-08T12:15:00Z", now)
	if err != nil || win.since.Format(time.RFC3339) != "2026-12-08T12:00:00Z" {
		t.Fatalf("window=%+v err=%v", win, err)
	}
}

func TestRuntimeExportCLIUsesReadOnlySnapshots(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	since, until := now.Add(-2*time.Minute).Format(time.RFC3339), now.Add(-time.Minute).Format(time.RFC3339)
	instance := api.InstanceResponse{ID: "instance-1", State: "running", StartedAt: since}
	// Both portions must be queried when this window straddles midnight.
	logs := runtimeExportTestFrame(instance.ID, since, "synthetic-runtime-marker", 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fp_live_x" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{
				Workloads: []api.ProjectWorkloadResponse{{Slug: "app-api", WorkloadName: "api", Status: "running"}},
			})
		case "/v1/apps/app-api/instances":
			if r.URL.Query().Get("history") != "true" {
				t.Error("instance history was not requested")
			}
			_ = json.NewEncoder(w).Encode([]api.InstanceResponse{instance})
		case "/v1/apps/app-api/logs":
			w.Header().Set("Content-Type", "text/event-stream")
			if r.URL.Query().Get("archive") == "1" {
				q := r.URL.Query()
				from, fromErr := time.Parse(time.RFC3339Nano, q.Get("since"))
				to, toErr := time.Parse(time.RFC3339Nano, q.Get("until"))
				if fromErr != nil || toErr != nil || !from.Before(to) || q.Get("date") != from.Format("2006-01-02") {
					t.Errorf("unexpected bounded archive query: %v", q)
				}
				_, _ = io.WriteString(w, logs+"event: end\ndata: {\"reason\":\"archive_complete\"}\n\n")
			} else {
				if q := r.URL.Query(); q.Get("since") != since || q.Get("until") != until || q.Get("follow") != "0" {
					t.Errorf("unexpected snapshot query: %v", q)
				}
				_, _ = io.WriteString(w, logs+"event: end\ndata: {}\n\n")
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	code := run([]string{"logs", "export", "--project", "shop", "--service", "api", "--since", since, "--until", until})
	if code != 0 || strings.Count(out.String(), "synthetic-runtime-marker") != 1 ||
		!strings.Contains(out.String(), "no_detected_gaps") {
		t.Fatalf("code=%d output=%s", code, out.String())
	}
}

func TestRuntimeExportRechecksReplicaThatParksDuringSnapshot(t *testing.T) {
	const day = "2026-12-08"
	start, stop := day+"T12:00:00Z", day+"T12:15:00Z"
	now, _ := time.Parse(time.RFC3339, day+"T13:00:00Z")
	win, err := parseRuntimeExportWindow(start, stop, now)
	if err != nil {
		t.Fatal(err)
	}
	old := api.InstanceResponse{ID: "parks", State: "running", StartedAt: start, Resident: true}
	sibling := api.InstanceResponse{ID: "sibling", State: "running", StartedAt: start, Resident: true}
	parked := old
	parked.State, parked.Resident, parked.ParkedAt = "parked", false, day+"T12:20:00Z"
	for _, tc := range []struct {
		name     string
		after    []api.InstanceResponse
		archive  string
		wantGap  string
		wantLine bool
	}{
		{"retained", []api.InstanceResponse{parked, sibling}, runtimeExportTestFrame(old.ID, start, "archived-replica-marker", 2) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n", "archive_flush_unverified", true},
		{"archive unavailable", []api.InstanceResponse{parked, sibling}, "event: end\ndata: {\"reason\":\"archive_missing\"}\n\n", "archive_missing", false},
		{"history lost replica", []api.InstanceResponse{sibling}, runtimeExportTestFrame(old.ID, start, "archived-replica-marker", 2) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n", "instance_changed_during_snapshot", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := runtimeExportFixture{
				live:      map[string]string{"app-api": runtimeExportTestFrame(sibling.ID, start, "live-replica-marker", 1) + "event: end\ndata: {}\n\n"},
				archive:   map[string]string{"app-api/parks/" + day: tc.archive},
				instances: map[string][]api.InstanceResponse{"app-api": {old, sibling}},
				after:     map[string][]api.InstanceResponse{"app-api": tc.after},
			}
			var artifact bytes.Buffer
			partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api"}, win, now, &artifact)
			got := artifact.String()
			if err != nil || partial != (tc.wantGap != "") || !strings.Contains(got, tc.wantGap) ||
				!strings.Contains(got, "live-replica-marker") || strings.Contains(got, "archived-replica-marker") != tc.wantLine ||
				strings.Join(f.reads, ",") != "app-api,app-api/parks/"+day {
				t.Fatalf("partial=%t err=%v reads=%v artifact=%s", partial, err, f.reads, got)
			}
		})
	}
}

func TestRuntimeExportSkipsInstanceAndDayOutsideExactWindow(t *testing.T) {
	const day = "2026-12-08"
	const next = "2026-12-09"
	start, stop := day+"T23:45:00Z", next+"T00:15:00Z"
	now, _ := time.Parse(time.RFC3339, next+"T13:00:00Z")
	win, err := parseRuntimeExportWindow(start, stop, now)
	if err != nil {
		t.Fatal(err)
	}
	f := runtimeExportFixture{
		live: map[string]string{"app-api": runtimeExportTestFrame("serving", start, "ok-marker", 1) + "event: end\ndata: {}\n\n"},
		archive: map[string]string{
			"app-api/serving/" + day:   "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n",
			"app-api/next-day/" + next: runtimeExportTestFrame("next-day", next+"T00:01:00Z", "at-midnight-marker", 1) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n",
		},
		instances: map[string][]api.InstanceResponse{"app-api": {
			{ID: "serving", State: "running", StartedAt: start},
			{ID: "next-day", State: "parked", StartedAt: next + "T00:00:00Z", ParkedAt: next + "T00:02:00Z"},
			{ID: "after-window", State: "parked", StartedAt: stop, ParkedAt: next + "T00:20:00Z"},
		}},
	}
	var artifact bytes.Buffer
	partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api"}, win, now, &artifact)
	if err != nil || !partial || !strings.Contains(artifact.String(), "archive_flush_unverified") || !strings.Contains(artifact.String(), "at-midnight-marker") ||
		strings.Join(f.reads, ",") != "app-api,app-api/serving/"+day+",app-api/next-day/"+next {
		t.Fatalf("partial=%t err=%v reads=%v artifact=%s", partial, err, f.reads, &artifact)
	}
}

func TestRuntimeExportParkedSignalStillNeedsMatchingTerminal(t *testing.T) {
	for _, tc := range []struct{ trailer, reason string }{
		{"", "missing_terminal_frame"},
		{"event: end\ndata: {}\n\n", "incomplete_terminal_frame"},
		{"event: end\ndata: {\"reason\":\"not_found\"}\n\n", "no_running_instance"},
	} {
		e := runtimeExport{}
		res := runtimeExportService{}
		stream := "event: degraded\ndata: {\"error\":\"no running instance\",\"code\":\"not_found\"}\n\n" + tc.trailer
		gap := e.read(t.Context(), &res, runtimeExportGap{Source: "live"}, io.NopCloser(strings.NewReader(stream)))
		if gap.Reason != tc.reason {
			t.Errorf("trailer %q: gap reason %q, want %q", tc.trailer, gap.Reason, tc.reason)
		}
	}
}

func TestRuntimeExportPreservesLegacyExportApp(t *testing.T) {
	var out bytes.Buffer
	old := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = old })
	if code := run([]string{"logs", "export", "--dry-run", "--since", "15m"}); code != 0 || !strings.Contains(out.String(), "export") {
		t.Fatalf("legacy log query for app named export: code=%d output=%q", code, &out)
	}

	for _, args := range [][]string{
		{"export"}, {"export", "--since", "15m"}, {"export", "--grep", "--until"},
		{"export", "--archive", "--instance", "id", "--date", "today"},
	} {
		if isRuntimeExportCommand(args) {
			t.Errorf("legacy args routed to range exporter: %v", args)
		}
	}
	for _, args := range [][]string{
		{"export", "--until", "x"}, {"export", "--service", "api", "--until=x"}, {"export", "--help"},
	} {
		if !isRuntimeExportCommand(args) {
			t.Errorf("export args routed to legacy logger: %v", args)
		}
	}
}

func TestRuntimeExportIncludesLastFractionalSecondOfParkedReplica(t *testing.T) {
	const day = "2026-12-08"
	now, _ := time.Parse(time.RFC3339, day+"T13:00:00Z")
	win, err := parseRuntimeExportWindow(day+"T12:00:00.100Z", day+"T12:00:00.800Z", now)
	if err != nil {
		t.Fatal(err)
	}
	f := runtimeExportFixture{
		live:    map[string]string{"app-api": "event: end\ndata: {}\n\n"},
		archive: map[string]string{"app-api/parked/" + day: runtimeExportTestFrame("parked", day+"T12:00:00.300Z", "fractional-marker", 1) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n"},
		instances: map[string][]api.InstanceResponse{"app-api": {
			{ID: "parked", State: "parked", StartedAt: day + "T11:00:00Z", ParkedAt: day + "T12:00:00Z"},
		}},
	}
	var artifact bytes.Buffer
	partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api"}, win, now, &artifact)
	if err != nil || !partial || !strings.Contains(artifact.String(), "archive_flush_unverified") || !strings.Contains(artifact.String(), "fractional-marker") {
		t.Fatalf("partial=%t err=%v artifact=%s", partial, err, &artifact)
	}
}

func TestRuntimeExportDoesNotTrustOlderArchiveAfterReplicaParks(t *testing.T) {
	const day = "2026-12-08"
	start, stop := day+"T12:00:00Z", day+"T12:15:00Z"
	for _, tc := range []struct {
		name, now, live, parkedAt, state string
	}{
		{"parked before both history reads", day + "T12:15:09Z", "event: end\ndata: {}\n\n", day + "T12:15:06Z", "parked"},
		{"retired across midnight without a receipt", "2026-12-09T12:00:00Z", "event: end\ndata: {}\n\n", "2026-12-09T00:01:06Z", "parked"},
		{"retirement time unknown", day + "T12:15:09Z", "event: end\ndata: {}\n\n", "", "stopped"},
		{"live replica absent from snapshot", day + "T12:15:09Z", "event: degraded\ndata: {\"code\":\"not_found\"}\n\nevent: end\ndata: {\"reason\":\"not_found\"}\n\n", "", "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now, _ := time.Parse(time.RFC3339, tc.now)
			win, err := parseRuntimeExportWindow(start, stop, now)
			if err != nil {
				t.Fatal(err)
			}
			f := runtimeExportFixture{
				live: map[string]string{"app-api": tc.live},
				archive: map[string]string{
					"app-api/replica/" + day: runtimeExportTestFrame("replica", start, "already-archived-marker", 1) + "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n",
				},
				instances: map[string][]api.InstanceResponse{
					"app-api": {{ID: "replica", State: tc.state, StartedAt: start, ParkedAt: tc.parkedAt}},
				},
			}
			var artifact bytes.Buffer
			partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api"}, win, now, &artifact)
			got := artifact.String()
			if err != nil || !partial || !strings.Contains(got, "already-archived-marker") ||
				!strings.Contains(got, "archive_flush_unverified") || strings.Contains(got, "no_detected_gaps") {
				t.Fatalf("partial=%t err=%v output=%s", partial, err, got)
			}
		})
	}
}
