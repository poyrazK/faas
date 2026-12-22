// adr: 20261222120000
package issues

import (
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/redact"
)

// EvidenceLimits bounds one Evidence. Smaller limits fit narrower channels.
type EvidenceLimits struct {
	Frames, Causes, CauseFrames, Breadcrumbs, LogLines, Releases, Routes int
	MessageBytes, FrameBytes, StackBytes, LogLineBytes                   int
}

// Evidence is what an agent needs to investigate one issue: the newest
// retained occurrence, the first release that had it and its spread. Every
// application string passes the ingest redactor again. It carries no customer,
// tenant or team identity, and names each kind of evidence it had to omit.
type Evidence struct {
	ID              string              `json:"id"`
	Title           string              `json:"title"`
	State           string              `json:"state"`
	Environment     string              `json:"environment"`
	FirstSeenAt     time.Time           `json:"first_seen_at"`
	LastSeenAt      time.Time           `json:"last_seen_at"`
	EventCount      int64               `json:"event_count"`
	RegressionCount int64               `json:"regression_count"`
	FixedIn         string              `json:"fixed_deployment_id,omitempty"`
	Impact          EvidenceImpact      `json:"impact"`
	FirstRelease    *EvidenceRelease    `json:"first_release,omitempty"`
	Releases        []EvidenceRelease   `json:"releases,omitempty"`
	Routes          []EvidenceRoute     `json:"routes,omitempty"`
	Latest          *EvidenceOccurrence `json:"latest_occurrence,omitempty"`
	Omitted         []string            `json:"omitted,omitempty"`
	Untrusted       bool                `json:"untrusted"`
	redactors       map[int]*redact.Redactor
}

// EvidenceImpact counts retained occurrences in the requested window.
type EvidenceImpact struct {
	WindowStart         time.Time `json:"window_start"`
	WindowEnd           time.Time `json:"window_end"`
	ObservedEvents      int64     `json:"observed_events"`
	IdentifiedCustomers int64     `json:"identified_customers"`
}

// EvidenceRelease is one deployment that had the issue.
type EvidenceRelease struct {
	DeploymentID string    `json:"deployment_id"`
	CommitSHA    string    `json:"commit_sha,omitempty"`
	EventCount   int64     `json:"event_count"`
	FirstSeenAt  time.Time `json:"first_seen_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
}

// EvidenceRoute is one route's share of the window's occurrences.
type EvidenceRoute struct {
	Route  string `json:"route"`
	Events int64  `json:"events"`
}

// EvidenceFrame is one stack frame, newest call first when the order is known.
type EvidenceFrame struct {
	File     string `json:"file"`
	Function string `json:"function,omitempty"`
	Line     int    `json:"line,omitempty"`
	InApp    bool   `json:"in_app"`
}

// EvidenceCause is one linked cause, ordered from immediate to deepest.
type EvidenceCause struct {
	ExceptionType string          `json:"exception_type"`
	Message       string          `json:"message"`
	Frames        []EvidenceFrame `json:"frames,omitempty"`
}

// EvidenceBreadcrumb is one event the app recorded before the failure.
type EvidenceBreadcrumb struct {
	At       time.Time `json:"at"`
	Category string    `json:"category"`
	Level    string    `json:"level"`
	Message  string    `json:"message"`
}

// EvidenceLogLine is one line logged shortly before a runtime failure.
type EvidenceLogLine struct {
	At     time.Time `json:"at"`
	Stream string    `json:"stream"`
	Line   string    `json:"line"`
}

// EvidenceOccurrence is the newest retained occurrence.
type EvidenceOccurrence struct {
	OccurredAt     time.Time            `json:"occurred_at"`
	DeploymentID   string               `json:"deployment_id"`
	SourceKind     string               `json:"source_kind,omitempty"`
	ExceptionType  string               `json:"exception_type"`
	Message        string               `json:"message"`
	ErrorCode      string               `json:"error_code,omitempty"`
	Route          string               `json:"route,omitempty"`
	HTTPStatus     int                  `json:"http_status,omitempty"`
	TraceID        string               `json:"trace_id,omitempty"`
	DebugRequestID string               `json:"debug_request_id,omitempty"`
	Frames         []EvidenceFrame      `json:"frames,omitempty"`
	StackTrace     string               `json:"stack_trace,omitempty"`
	Causes         []EvidenceCause      `json:"causes,omitempty"`
	Breadcrumbs    []EvidenceBreadcrumb `json:"breadcrumbs,omitempty"`
	LogsStatus     string               `json:"runtime_logs_status,omitempty"`
	Logs           []EvidenceLogLine    `json:"runtime_logs,omitempty"`
}

// evidenceReleasePages bounds the older release pages FirstRelease reads.
const evidenceReleasePages = 4

// FirstRelease finds the earliest release recorded for the issue. Releases
// come newest first, so it follows the cursor through page. It returns nil
// when none is recorded or when more pages remain than it reads.
func FirstRelease(d api.IssueDetail, page func(cursor string) (api.IssueDetail, error)) (*api.IssueRelease, error) {
	for range evidenceReleasePages {
		if d.NextReleaseCursor == "" {
			break
		}
		next, err := page(d.NextReleaseCursor)
		if err != nil {
			return nil, err
		}
		d = next
	}
	if d.NextReleaseCursor != "" || len(d.Releases) == 0 {
		return nil, nil
	}
	return &d.Releases[len(d.Releases)-1], nil
}

// BuildEvidence projects one issue detail within limits. first may be nil.
func BuildEvidence(d api.IssueDetail, first *api.IssueRelease, l EvidenceLimits) Evidence {
	i := d.Issue
	e := Evidence{ID: i.ID, State: i.State, Environment: i.Environment, FirstSeenAt: i.FirstSeenAt, LastSeenAt: i.LastSeenAt,
		EventCount: i.EventCount, RegressionCount: i.RegressionCount, FixedIn: i.FixedDeploymentID, Untrusted: true,
		Impact: EvidenceImpact{WindowStart: d.Impact.WindowStart, WindowEnd: d.Impact.WindowEnd,
			ObservedEvents: d.Impact.ObservedEvents, IdentifiedCustomers: d.Impact.IdentifiedCustomers},
		redactors: map[int]*redact.Redactor{}}
	e.Title = e.text(i.Title, l.MessageBytes)
	if first != nil {
		r := evidenceRelease(*first)
		e.FirstRelease = &r
	} else {
		e.omit("first_release")
	}
	for _, r := range d.Releases[:e.bound(len(d.Releases), l.Releases, "releases")] {
		e.Releases = append(e.Releases, evidenceRelease(r))
	}
	if d.NextReleaseCursor != "" {
		e.omit("releases")
	}
	for _, r := range d.Routes[:e.bound(len(d.Routes), l.Routes, "routes")] {
		e.Routes = append(e.Routes, EvidenceRoute{Route: e.text(r.Route, l.FrameBytes), Events: r.Events})
	}
	if len(d.Events) == 0 {
		e.omit("latest_occurrence")
		return e
	}
	e.Latest = e.occurrence(d.Events[0], l)
	return e
}

func (e *Evidence) occurrence(o api.IssueOccurrence, l EvidenceLimits) *EvidenceOccurrence {
	out := &EvidenceOccurrence{OccurredAt: o.OccurredAt, DeploymentID: o.DeploymentID, SourceKind: o.SourceKind,
		ExceptionType: e.text(o.ExceptionType, l.FrameBytes), Message: e.text(o.Message, l.MessageBytes), ErrorCode: e.text(o.ErrorCode, l.FrameBytes),
		Route: e.text(o.Route, l.FrameBytes), HTTPStatus: o.HTTPStatus, TraceID: o.TraceID, DebugRequestID: o.DebugRequestID}
	out.Frames = e.frames(o.Frames, o.FrameOrder, l.Frames, l.FrameBytes)
	if len(out.Frames) == 0 && o.StackTrace != "" {
		if l.StackBytes > 0 {
			out.StackTrace = e.text(o.StackTrace, l.StackBytes)
		} else {
			e.omit("stack_trace")
		}
	}
	for _, c := range o.Causes[:e.bound(len(o.Causes), l.Causes, "causes")] {
		out.Causes = append(out.Causes, EvidenceCause{ExceptionType: e.text(c.ExceptionType, l.FrameBytes), Message: e.text(c.Message, l.MessageBytes),
			Frames: e.frames(c.Frames, c.FrameOrder, l.CauseFrames, l.FrameBytes)})
	}
	if o.CausesIncomplete {
		e.omit("causes")
	}
	// Breadcrumbs and log lines run oldest first; the last ones matter most.
	for _, b := range o.Breadcrumbs[len(o.Breadcrumbs)-e.bound(len(o.Breadcrumbs), l.Breadcrumbs, "breadcrumbs"):] {
		out.Breadcrumbs = append(out.Breadcrumbs, EvidenceBreadcrumb{At: b.OccurredAt, Category: e.text(b.Category, l.FrameBytes), Level: b.Level, Message: e.text(b.Message, l.LogLineBytes)})
	}
	if logs := o.RuntimeLogs; logs != nil {
		out.LogsStatus = logs.Status
		for _, line := range logs.Lines[len(logs.Lines)-e.bound(len(logs.Lines), l.LogLines, "runtime_logs"):] {
			out.Logs = append(out.Logs, EvidenceLogLine{At: line.At, Stream: line.Stream, Line: e.text(line.Line, l.LogLineBytes)})
		}
	}
	return out
}

// frames keeps the innermost frame and the app's own frames ahead of library
// frames, then restores call order.
func (e *Evidence) frames(in []api.IssueFrame, order string, limit, bytes int) []EvidenceFrame {
	in = slices.Clone(in)
	if order == "oldest-first" {
		slices.Reverse(in)
	}
	n := e.bound(len(in), limit, "frames")
	if n == 0 {
		return nil
	}
	keep := make([]bool, len(in))
	keep[0] = true
	n--
	for _, inApp := range []bool{true, false} {
		for i, f := range in {
			if n > 0 && !keep[i] && f.InApp == inApp {
				keep[i] = true
				n--
			}
		}
	}
	var out []EvidenceFrame
	for i, f := range in {
		if keep[i] {
			out = append(out, EvidenceFrame{File: e.text(f.File, bytes), Function: e.text(f.Function, bytes), Line: f.Line, InApp: f.InApp})
		}
	}
	return out
}

func (e *Evidence) bound(n, limit int, kind string) int {
	if n > limit {
		e.omit(kind)
		return limit
	}
	return n
}

func (e *Evidence) omit(kind string) {
	if !slices.Contains(e.Omitted, kind) {
		e.Omitted = append(e.Omitted, kind)
	}
}

func (e *Evidence) text(s string, limit int) string {
	r := e.redactors[limit]
	if r == nil {
		r = redact.New(limit)
		e.redactors[limit] = r
	}
	out, names := r.Apply(s)
	if slices.Contains(names, "truncated") {
		e.omit("long_text")
	}
	return out
}

func evidenceRelease(r api.IssueRelease) EvidenceRelease {
	return EvidenceRelease{DeploymentID: r.DeploymentID, CommitSHA: r.CommitSHA, EventCount: r.EventCount, FirstSeenAt: r.FirstSeenAt, LastSeenAt: r.LastSeenAt}
}
