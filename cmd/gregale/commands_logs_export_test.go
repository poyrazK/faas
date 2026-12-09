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
}

func (f *runtimeExportFixture) GetProject(context.Context, string) (api.ProjectResponse, error) {
	workloads := []api.ProjectWorkloadResponse{
		{Slug: "app-api", WorkloadName: "api", Status: "running"},
		{Slug: "app-billing", WorkloadName: "billing", Status: "running"},
		{Slug: "app-web", WorkloadName: "web", Status: "running"},
	}
	return api.ProjectResponse{Slug: "shop", Workloads: workloads}, nil
}

func (f *runtimeExportFixture) ListInstancesWithHistory(_ context.Context, slug string, history bool) ([]api.InstanceResponse, error) {
	if !history {
		return nil, fmt.Errorf("expected history")
	}
	return f.instances[slug], nil
}

func (f *runtimeExportFixture) StreamAppLogs(_ context.Context, slug, deployment string, follow bool, filter api.LogFilter) (io.ReadCloser, error) {
	if follow || deployment != "" {
		return nil, fmt.Errorf("expected one snapshot")
	}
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
	parked := "event: degraded\ndata: {\"code\":\"not_found\"}\n\n"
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
			"app-billing": {{ID: "ib", State: "parked", StartedAt: day + "T11:00:00Z", ParkedAt: day + "T12:20:00Z"}},
		},
	}
	var artifact bytes.Buffer
	partial, err := runRuntimeExport(t.Context(), &f, "shop", []string{"api", "billing"}, win, now, &artifact)
	if err != nil || partial {
		t.Fatalf("partial=%t err=%v: %s", partial, err, &artifact)
	}
	res := artifact.String()
	lines := strings.Split(strings.TrimSpace(res), "\n")
	if len(lines) != 3 || strings.Count(res, "start-inclusive") != 1 ||
		!strings.Contains(lines[0], "start-inclusive") || !strings.Contains(lines[1], "retained-billing") ||
		strings.Contains(res, "end-exclusive") || strings.Contains(res, "before") || !strings.Contains(lines[2], "no_detected_gaps") ||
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
				Slug: "shop", Workloads: []api.ProjectWorkloadResponse{{Slug: "app-api", WorkloadName: "api", Status: "running"}},
			})
		case "/v1/apps/app-api/instances":
			if r.URL.Query().Get("history") != "true" {
				t.Error("instance history was not requested")
			}
			_ = json.NewEncoder(w).Encode([]api.InstanceResponse{instance})
		case "/v1/apps/app-api/logs":
			w.Header().Set("Content-Type", "text/event-stream")
			if r.URL.Query().Get("archive") == "1" {
				_, _ = io.WriteString(w, logs+"event: end\ndata: {\"reason\":\"archive_complete\"}\n\n")
			} else {
				if q := r.URL.Query(); q.Get("since") != since || q.Get("follow") != "0" {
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
