package runtimeissues

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logarchive"
	"github.com/onebox-faas/faas/pkg/redact"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// evidenceInterval is how often the attacher looks for due evidence.
	evidenceInterval = 30 * time.Second
	// evidenceBatch bounds the archive reads of one tick.
	evidenceBatch = 50
	// archiveLineMaxBytes bounds one archived JSONL record, as the gateway's
	// archive reader does.
	archiveLineMaxBytes = 1 << 20
)

// ArchiveReader opens one instance's archived UTC day (logarchive.S3Client).
type ArchiveReader interface {
	OpenDay(ctx context.Context, instance, day string) (io.ReadCloser, error)
}

// Evidence outcomes, the metric's outcome label.
const (
	EvidenceAttached = "attached"
	EvidenceNone     = "none"
	EvidenceRetry    = "retry"
	EvidenceFailed   = "failed"
)

// Attacher is the second pass of ADR-20261215205834 decision 4: once the
// archive has had time to ship an instance's final lines, it reads the last
// IssueRuntimeLogLinesMax lines before the failure and attaches them to the
// occurrence, redacted, or records that none were archived by the deadline.
type Attacher struct {
	// Released is the flag's kill switch; while it reports false the
	// attacher reads nothing. Nil means released.
	Released func() bool

	store    state.IssueRuntimeLogEvidenceStore
	archive  ArchiveReader
	now      func() time.Time
	log      *slog.Logger
	outcomes *prometheus.CounterVec
}

// NewAttacher builds an attacher. archive may be nil when the log archive is
// off: every occurrence then records that no lines were archived. reg may be
// nil in tests.
func NewAttacher(store state.IssueRuntimeLogEvidenceStore, archive ArchiveReader, now func() time.Time, reg prometheus.Registerer, log *slog.Logger) *Attacher {
	if log == nil {
		log = slog.Default()
	}
	a := &Attacher{
		store: store, archive: archive, now: now, log: log,
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "apid_issue_runtime_log_evidence_total",
			Help: "Archive reads for runtime failure log evidence in Gregale Issues, by outcome (ADR-20261215205834).",
		}, []string{"outcome"}),
	}
	if reg != nil {
		reg.MustRegister(a.outcomes)
	}
	return a
}

// Run ticks until ctx ends.
func (a *Attacher) Run(ctx context.Context) {
	ticker := time.NewTicker(evidenceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.Tick(ctx); err != nil && ctx.Err() == nil {
				a.log.Warn("runtime issue log evidence tick failed", "err", err)
			}
		}
	}
}

// Tick settles the evidence due now.
func (a *Attacher) Tick(ctx context.Context) error {
	if a.Released != nil && !a.Released() {
		return nil
	}
	now := a.now().UTC()
	due, err := a.store.ListDueIssueRuntimeLogEvidence(ctx, now, evidenceBatch)
	if err != nil {
		return fmt.Errorf("runtime issues: list due log evidence: %w", err)
	}
	for _, ev := range due {
		status, lines, next := a.decide(ctx, ev, now)
		if err := a.store.SettleIssueRuntimeLogEvidence(ctx, ev.IssueRuntimeLogEvidenceKey, status, lines, next); err != nil {
			a.outcomes.WithLabelValues(EvidenceFailed).Inc()
			return fmt.Errorf("runtime issues: settle log evidence %s: %w", ev.EventID, err)
		}
		switch status {
		case api.IssueRuntimeLogsAttached:
			a.outcomes.WithLabelValues(EvidenceAttached).Inc()
		case api.IssueRuntimeLogsNone:
			a.outcomes.WithLabelValues(EvidenceNone).Inc()
		default:
			a.outcomes.WithLabelValues(EvidenceRetry).Inc()
		}
	}
	return nil
}

// decide reads the archive once and returns the evidence's next state.
func (a *Attacher) decide(ctx context.Context, ev state.IssueRuntimeLogEvidence, now time.Time) (string, []api.IssueRuntimeLogLine, time.Time) {
	deadline := ev.FailedAt.Add(api.IssueRuntimeLogDeadline)
	if a.archive == nil {
		return api.IssueRuntimeLogsNone, nil, now
	}
	lines, err := LastLines(ctx, a.archive, ev.InstanceID, ev.FailedAt)
	if err != nil && !logarchive.IsPermanent(err) {
		a.log.Warn("runtime issue log evidence: archive read failed", "instance", ev.InstanceID, "err", err)
	}
	if len(lines) > 0 {
		return api.IssueRuntimeLogsAttached, lines, now
	}
	if !now.Before(deadline) {
		return api.IssueRuntimeLogsNone, nil, now
	}
	next := now.Add(api.IssueRuntimeLogRetryInterval)
	if next.After(deadline) {
		next = deadline
	}
	return api.IssueRuntimeLogsPending, nil, next
}

type archivedLine struct {
	Stream    string    `json:"stream"`
	WrittenAt time.Time `json:"ts"`
	Line      string    `json:"msg"`
}

// LastLines reads the instance's archived lines written in the
// IssueRuntimeLogLookback before failedAt (and the second after, for lines
// flushed at the moment of failure), and returns the last
// IssueRuntimeLogLinesMax of them, oldest first, redacted and capped. A
// failure just after midnight also reads the day before. It returns the lines
// read so far with an error when an archive read fails part way.
func LastLines(ctx context.Context, archive ArchiveReader, instance string, failedAt time.Time) ([]api.IssueRuntimeLogLine, error) {
	from, until := failedAt.Add(-api.IssueRuntimeLogLookback), failedAt.Add(time.Second)
	days := []string{from.UTC().Format("2006-01-02")}
	if last := until.UTC().Format("2006-01-02"); last != days[0] {
		days = append(days, last)
	}
	var window []archivedLine
	var readErr error
	for _, day := range days {
		got, err := readDay(ctx, archive, instance, day, from, until)
		window = append(window, got...)
		if err != nil {
			readErr = err
		}
	}
	return boundLines(window), readErr
}

// readDay keeps the day's lines in [from, until], newest
// IssueRuntimeLogLinesMax only.
func readDay(ctx context.Context, archive ArchiveReader, instance, day string, from, until time.Time) ([]archivedLine, error) {
	body, err := archive.OpenDay(ctx, instance, day)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	gz, err := gzip.NewReader(body)
	if err != nil {
		return nil, fmt.Errorf("runtime issues: open archived day: %w", err)
	}
	defer func() { _ = gz.Close() }()
	scanner := bufio.NewScanner(gz)
	scanner.Buffer(make([]byte, 0, 64<<10), archiveLineMaxBytes)
	var out []archivedLine
	for scanner.Scan() {
		var line archivedLine
		if json.Unmarshal(scanner.Bytes(), &line) != nil || line.WrittenAt.Before(from) || line.WrittenAt.After(until) {
			continue
		}
		out = append(out, line)
		if len(out) > api.IssueRuntimeLogLinesMax {
			out = out[1:]
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return out, fmt.Errorf("runtime issues: read archived day: %w", err)
	}
	return out, nil
}

// boundLines keeps the newest lines, redacts each as an SDK message is
// redacted, and drops the oldest until the stored array fits its cap.
func boundLines(window []archivedLine) []api.IssueRuntimeLogLine {
	if len(window) > api.IssueRuntimeLogLinesMax {
		window = window[len(window)-api.IssueRuntimeLogLinesMax:]
	}
	out := make([]api.IssueRuntimeLogLine, 0, len(window))
	for _, l := range window {
		text := strings.ReplaceAll(strings.ToValidUTF8(strings.TrimRight(l.Line, "\r\n"), ""), "\x00", "�")
		text, _ = redact.New(api.IssueRuntimeLogLineMaxBytes).Apply(text)
		stream := l.Stream
		if stream != "stdout" && stream != "stderr" {
			stream = "stdout"
		}
		out = append(out, api.IssueRuntimeLogLine{At: l.WrittenAt.UTC(), Stream: stream, Line: text})
	}
	for len(out) > 0 {
		raw, _ := json.Marshal(out)
		if len(raw) <= api.IssueRuntimeLogLinesMaxBytes {
			break
		}
		out = out[1:]
	}
	return out
}
