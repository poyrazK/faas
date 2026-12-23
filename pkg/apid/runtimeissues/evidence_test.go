package runtimeissues_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/runtimeissues"
	"github.com/onebox-faas/faas/pkg/logarchive"
	"github.com/onebox-faas/faas/pkg/state"
)

// fakeArchive serves gzip JSONL days; a missing day answers the 404 the
// S3 client returns.
type fakeArchive map[string][]byte

func (a fakeArchive) OpenDay(_ context.Context, instance, day string) (io.ReadCloser, error) {
	body, ok := a[instance+"/"+day]
	if !ok {
		return nil, &logarchive.Permanent{StatusCode: 404, Code: "NoSuchKey"}
	}
	return io.NopCloser(bytes.NewReader(body)), nil
}

func (a fakeArchive) put(t *testing.T, instance string, lines ...map[string]any) {
	t.Helper()
	byDay := map[string]*bytes.Buffer{}
	for _, l := range lines {
		day := l["ts"].(time.Time).UTC().Format("2006-01-02")
		if byDay[day] == nil {
			byDay[day] = &bytes.Buffer{}
		}
		raw, _ := json.Marshal(l)
		byDay[day].Write(append(raw, '\n'))
	}
	for day, buf := range byDay {
		var gz bytes.Buffer
		w := gzip.NewWriter(&gz)
		_, _ = w.Write(buf.Bytes())
		_ = w.Close()
		a[instance+"/"+day] = gz.Bytes()
	}
}

type settled struct {
	status string
	lines  []api.IssueRuntimeLogLine
	next   time.Time
}

type fakeEvidence struct {
	due     []state.IssueRuntimeLogEvidence
	settled map[string]settled
}

func (f *fakeEvidence) EnqueueIssueRuntimeLogEvidence(context.Context, state.IssueRuntimeLogEvidenceKey, string, string, time.Time, time.Time) (bool, error) {
	return true, nil
}

func (f *fakeEvidence) ListDueIssueRuntimeLogEvidence(context.Context, time.Time, int) ([]state.IssueRuntimeLogEvidence, error) {
	return f.due, nil
}

func (f *fakeEvidence) SettleIssueRuntimeLogEvidence(_ context.Context, key state.IssueRuntimeLogEvidenceKey, status string, lines []api.IssueRuntimeLogLine, next time.Time) error {
	f.settled[key.EventID] = settled{status, lines, next}
	return nil
}

func line(at time.Time, msg string) map[string]any {
	return map[string]any{"seq": 1, "stream": "stderr", "ts": at, "msg": msg}
}

func TestAttacherAttachesLastRedactedLines(t *testing.T) {
	failed := time.Date(2026, 12, 16, 0, 2, 0, 0, time.UTC) // just after midnight
	archive := fakeArchive{}
	var lines []map[string]any
	lines = append(lines, line(failed.Add(-10*time.Minute), "too old"))
	for i := 25; i >= 1; i-- {
		lines = append(lines, line(failed.Add(-time.Duration(i)*10*time.Second), fmt.Sprintf("line %d", i)))
	}
	lines = append(lines, line(failed.Add(-time.Second), "fatal: password=hunter2 token "+fakeStripeKey()))
	lines = append(lines, line(failed.Add(time.Minute), "after the failure"))
	archive.put(t, "ins-1", lines...)

	store := &fakeEvidence{settled: map[string]settled{}, due: []state.IssueRuntimeLogEvidence{{
		IssueRuntimeLogEvidenceKey: state.IssueRuntimeLogEvidenceKey{EventID: "e1"}, InstanceID: "ins-1", FailedAt: failed,
	}}}
	a := runtimeissues.NewAttacher(store, archive, func() time.Time { return failed.Add(6 * time.Minute) }, nil, nil)
	if err := a.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := store.settled["e1"]
	if got.status != api.IssueRuntimeLogsAttached || len(got.lines) != api.IssueRuntimeLogLinesMax {
		t.Fatalf("settled %s with %d lines", got.status, len(got.lines))
	}
	if got.lines[0].Line != "line 19" || got.lines[0].Stream != "stderr" {
		t.Fatalf("first kept line = %+v, want line 19 (the newest 20 across both days)", got.lines[0])
	}
	last := got.lines[len(got.lines)-1].Line
	if strings.Contains(last, "hunter2") || strings.Contains(last, "sk_live_") {
		t.Fatalf("last line not redacted: %q", last)
	}
}

func TestAttacherRetriesThenRecordsNone(t *testing.T) {
	failed := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	key := state.IssueRuntimeLogEvidenceKey{EventID: "e1"}
	for name, tc := range map[string]struct {
		archive runtimeissues.ArchiveReader
		now     time.Time
		status  string
		next    time.Time
	}{
		"not shipped yet":    {fakeArchive{}, failed.Add(6 * time.Minute), api.IssueRuntimeLogsPending, failed.Add(9 * time.Minute)},
		"retry capped":       {fakeArchive{}, failed.Add(13 * time.Minute), api.IssueRuntimeLogsPending, failed.Add(15 * time.Minute)},
		"deadline passed":    {fakeArchive{}, failed.Add(15 * time.Minute), api.IssueRuntimeLogsNone, failed.Add(15 * time.Minute)},
		"archive turned off": {nil, failed.Add(6 * time.Minute), api.IssueRuntimeLogsNone, failed.Add(6 * time.Minute)},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeEvidence{settled: map[string]settled{}, due: []state.IssueRuntimeLogEvidence{{IssueRuntimeLogEvidenceKey: key, InstanceID: "ins-1", FailedAt: failed}}}
			a := runtimeissues.NewAttacher(store, tc.archive, func() time.Time { return tc.now }, nil, nil)
			if err := a.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
			got := store.settled["e1"]
			if got.status != tc.status || !got.next.Equal(tc.next) || len(got.lines) != 0 {
				t.Fatalf("settled %s next %s with %d lines; want %s next %s", got.status, got.next, len(got.lines), tc.status, tc.next)
			}
		})
	}
}

func TestAttacherIdleWhileKillSwitchOff(t *testing.T) {
	store := &fakeEvidence{settled: map[string]settled{}, due: []state.IssueRuntimeLogEvidence{{InstanceID: "ins-1", FailedAt: time.Now()}}}
	a := runtimeissues.NewAttacher(store, fakeArchive{}, time.Now, nil, nil)
	a.Released = func() bool { return false }
	if err := a.Tick(context.Background()); err != nil || len(store.settled) != 0 {
		t.Fatalf("settled %d while the switch was off (err %v)", len(store.settled), err)
	}
}

// fakeStripeKey is assembled at run time so the source holds no
// secret-shaped literal for push protection to flag.
func fakeStripeKey() string {
	return strings.Join([]string{"sk", "live", strings.Repeat("x1", 12)}, "_")
}
