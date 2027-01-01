// Package releasecause finds the change that broke a release
// (ADR-20270101150000): it compares the errors and routes that got worse with
// the files each commit changed.
package releasecause

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

// Change is one commit on the branch the release was built from, with the
// files it changed. Files is nil when they were not read.
type Change struct {
	Commit api.ReleaseNotesCommit
	Pull   api.ReleaseNotesPullRequest
	Files  []githubd.CommitFile
}

// Error is an exception the release raised and the one before it did not.
type Error struct {
	Failure api.ReleaseCauseFailure
	// Frames are the app's own, the failing one first.
	Frames []api.IssueFrame
}

// Inputs is what Find judges.
type Inputs struct {
	// Changes are newest first.
	Changes []Change
	Errors  []Error
	Routes  []api.ReleaseCauseFailure
	// Root is the app's directory in the repository.
	Root string
	// Complete means Changes holds every change with its files.
	Complete bool
	// OnlyCode means no setting changed with the code.
	OnlyCode bool
}

// Mainline keeps the commits made on the branch itself, newest first. A merge
// commit stands for the commits it brought.
func Mainline(commits []githubd.ComparedCommit, head string) []githubd.ComparedCommit {
	bySHA := make(map[string]githubd.ComparedCommit, len(commits))
	for _, c := range commits {
		bySHA[c.SHA] = c
	}
	var out []githubd.ComparedCommit
	for at := head; ; {
		c, ok := bySHA[at]
		if !ok {
			return out
		}
		delete(bySHA, at) // a cycle cannot be, but must not hang
		out = append(out, c)
		if len(c.Parents) == 0 {
			return out
		}
		at = c.Parents[0]
	}
}

// NewError reads where an issue was raised.
func NewError(issue state.ReleaseCauseIssue) Error {
	out := Error{Failure: api.ReleaseCauseFailure{Kind: api.ReleaseCauseError, Title: issue.Title, IssueID: issue.ID, Events: issue.Events, Route: issue.Event.Route}}
	// The deepest cause raised first, so its frames come first.
	for _, cause := range slices.Backward(issue.Event.Causes) {
		out.Frames = append(out.Frames, appFrames(cause.Frames, cause.FrameOrder)...)
	}
	out.Frames = append(out.Frames, appFrames(issue.Event.Frames, issue.Event.FrameOrder)...)
	out.Frames = out.Frames[:min(len(out.Frames), api.ReleaseCauseFramesMax)]
	if len(out.Frames) > 0 {
		out.Failure.File, out.Failure.Line = out.Frames[0].File, out.Frames[0].Line
	}
	return out
}

func appFrames(frames []api.IssueFrame, order string) []api.IssueFrame {
	out := slices.DeleteFunc(slices.Clone(frames), func(f api.IssueFrame) bool { return !f.InApp || f.File == "" })
	if order == "oldest-first" {
		slices.Reverse(out)
	}
	return out
}

// RouteSample is one release's requests on one route.
type RouteSample struct {
	Requests, ServerErrors int64
	P95MS                  int
}

// WorseRoutes lists the routes the release served worse, failing ones first.
func WorseRoutes(release, baseline map[string]RouteSample) []api.ReleaseCauseFailure {
	var out []api.ReleaseCauseFailure
	for route, now := range release {
		before := baseline[route]
		f := api.ReleaseCauseFailure{Route: route, Title: route, Requests: now.Requests, ServerErrors: now.ServerErrors, P95MS: now.P95MS, BaselineP95MS: before.P95MS}
		_, slow := canary.LatencyRegression(canary.HealthWindow{Requests: now.Requests, P95LatencyMS: float64(now.P95MS)},
			canary.HealthWindow{Requests: before.Requests, P95LatencyMS: float64(before.P95MS)})
		switch {
		case now.ServerErrors > 0 && share(now) > 2*share(before)+0.01:
			f.Kind = api.ReleaseCauseFailingRoute
		case slow:
			f.Kind = api.ReleaseCauseSlowRoute
		default:
			continue
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b api.ReleaseCauseFailure) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(b.ServerErrors, a.ServerErrors),
			cmp.Compare(b.P95MS-b.BaselineP95MS, a.P95MS-a.BaselineP95MS), cmp.Compare(a.Route, b.Route))
	})
	return out[:min(len(out), api.ReleaseCauseRoutesMax)]
}

func share(s RouteSample) float64 {
	if s.Requests == 0 {
		return 0
	}
	return float64(s.ServerErrors) / float64(s.Requests)
}

// Evidence weights. Only an error raised on a changed line names a change by
// itself; a file name that resembles a route is a hint.
const (
	weightLine      = 100
	weightOtherLine = 80
	weightFile      = 60
	weightOnly      = 50
	weightOtherFile = 40
	weightRoute     = 20
)

type judged struct {
	api.ReleaseCauseSuspect
	score int
}

func (j *judged) add(weight int, e api.ReleaseCauseEvidence) {
	switch {
	case slices.Contains(j.Evidence, e):
	case weight > j.score: // The strongest reason comes first.
		j.Evidence = slices.Insert(j.Evidence, 0, e)
	default:
		j.Evidence = append(j.Evidence, e)
	}
	j.Evidence = j.Evidence[:min(len(j.Evidence), api.ReleaseCauseEvidenceMax)]
	j.score = max(j.score, weight)
}

// Find ranks the changes and says whether the evidence singles one out.
func Find(in Inputs) (status string, suspects []api.ReleaseCauseSuspect) {
	found := make([]judged, len(in.Changes))
	for i, c := range in.Changes {
		found[i].ReleaseCauseSuspect = suspect(c)
	}
	for _, e := range in.Errors {
		for depth, frame := range e.Frames {
			in.blameFrame(found, e, frame, depth)
		}
	}
	for _, route := range in.Routes {
		in.blameRoute(found, route)
	}
	if len(found) == 1 && in.Complete {
		weight, detail := weightOnly, "the only change in this release"
		if !in.OnlyCode {
			weight, detail = weightOtherFile, "the only code change in this release; settings changed too"
		}
		found[0].add(weight, api.ReleaseCauseEvidence{Kind: api.ReleaseCauseOnlyChange, Detail: detail})
	}
	found = slices.DeleteFunc(found, func(j judged) bool { return j.score == 0 })
	slices.SortStableFunc(found, func(a, b judged) int { return cmp.Compare(b.score, a.score) })
	status = api.ReleaseCauseUnclear
	if len(found) > 0 && found[0].score > weightRoute && (len(found) == 1 || found[0].score > found[1].score) {
		status = api.ReleaseCauseLikely
	}
	suspects = []api.ReleaseCauseSuspect{}
	for _, j := range found[:min(len(found), api.ReleaseCauseSuspectsMax)] {
		j.Confidence = confidence(j.score, in)
		suspects = append(suspects, j.ReleaseCauseSuspect)
	}
	return status, suspects
}

func confidence(score int, in Inputs) string {
	switch {
	case score >= weightOtherLine, score == weightOnly && in.OnlyCode:
		return api.ReleaseCauseHigh
	case score > weightRoute:
		return api.ReleaseCauseMedium
	}
	return api.ReleaseCauseLow
}

func suspect(c Change) api.ReleaseCauseSuspect {
	out := api.ReleaseCauseSuspect{CommitSHA: c.Commit.SHA, Title: c.Commit.Subject, Author: c.Commit.Author, URL: c.Commit.URL}
	if c.Pull.Number != 0 {
		out.PullRequest, out.Title, out.URL = c.Pull.Number, c.Pull.Title, c.Pull.URL
	}
	return out
}

// blameFrame finds the changes to the file a stack frame is in. Lines are
// compared only for the newest change to a file: later ones move them.
func (in Inputs) blameFrame(found []judged, e Error, frame api.IssueFrame, depth int) {
	at := framePath(frame.File)
	moved := false
	for i, c := range in.Changes {
		for _, f := range c.Files {
			same, exact := sameFile(at, f.Path, in.Root)
			if !same || notServed(f.Path) {
				continue
			}
			weight, kind := weightFile, api.ReleaseCauseErrorFile
			if depth > 0 {
				weight = weightOtherFile
			}
			detail := fmt.Sprintf("changed %s, where %q was raised", f.Path, e.Failure.Title)
			if depth > 0 {
				detail = fmt.Sprintf("changed %s, which is in the stack of %q", f.Path, e.Failure.Title)
			}
			line := 0
			if exact && !moved && frame.Line > 0 && patchTouches(f.Patch, frame.Line) {
				weight, kind, line = weightLine, api.ReleaseCauseErrorLine, frame.Line
				if depth > 0 {
					weight = weightOtherLine
				}
				detail = fmt.Sprintf("changed line %d of %s, which is in the stack of %q", line, f.Path, e.Failure.Title)
			}
			moved = true
			found[i].add(weight, api.ReleaseCauseEvidence{Kind: kind, Detail: detail, File: f.Path, Line: line})
		}
	}
}

func (in Inputs) blameRoute(found []judged, route api.ReleaseCauseFailure) {
	word := routeWord(route.Route)
	for i, c := range in.Changes {
		for _, f := range c.Files {
			if namesRoute(strings.TrimPrefix(f.Path, strings.Trim(in.Root, "/")+"/"), word) {
				verb := "fails"
				if route.Kind == api.ReleaseCauseSlowRoute {
					verb = "got slower"
				}
				found[i].add(weightRoute, api.ReleaseCauseEvidence{Kind: api.ReleaseCauseRouteFile, File: f.Path,
					Detail: fmt.Sprintf("changed %s, and %s %s", f.Path, route.Route, verb)})
				break
			}
		}
	}
}

// Summary is the answer in one line.
func Summary(c api.ReleaseCause) string {
	switch c.Status {
	case api.ReleaseCauseNoFailure:
		return "This release was not rolled back and fails no more than the one before it."
	case api.ReleaseCauseFirstRelease:
		return "This is the first release of its environment, so there is nothing to compare it with."
	case api.ReleaseCauseNoCodeChange:
		if c.OtherChanges != "" {
			return "The code is the same as in the release before; what changed: " + c.OtherChanges + "."
		}
		return "The code is the same as in the release before."
	case api.ReleaseCauseUnavailable:
		return "The changes in this release could not be read: " + c.Note + "."
	case api.ReleaseCauseLikely:
		s := c.Suspects[0]
		return fmt.Sprintf("Likely %s %q: it %s.", Name(s), s.Title, asVerb(s.Evidence[0].Detail))
	}
	if len(c.Suspects) > 0 {
		return fmt.Sprintf("No single change stands out. %d of %d changes touch what failed.", len(c.Suspects), c.ChangesChecked)
	}
	return fmt.Sprintf("None of the %d changes checked touches what failed.", c.ChangesChecked)
}

func asVerb(detail string) string {
	if strings.HasPrefix(detail, "the only") {
		return "is " + detail
	}
	return detail
}

// Name is how people call a suspect.
func Name(s api.ReleaseCauseSuspect) string {
	if s.PullRequest != 0 {
		return fmt.Sprintf("pull request #%d", s.PullRequest)
	}
	return "commit " + s.CommitSHA[:min(7, len(s.CommitSHA))]
}

// OtherChanges names the settings a release changed besides its code.
func OtherChanges(d api.ReleaseDiff) string {
	var out []string
	count := func(n int, one string) {
		switch {
		case n == 1:
			out = append(out, "1 "+one)
		case n > 1:
			out = append(out, fmt.Sprintf("%d %ss", n, one))
		}
	}
	count(len(d.Config.Variables), "variable")
	count(len(d.Config.Secrets), "secret")
	count(len(d.Runtime), "runtime setting")
	if d.FeatureFlags != nil {
		count(d.FeatureFlags.ChangeCount, "feature flag")
	}
	if d.RoutePolicy != nil {
		count(d.RoutePolicy.ChangeCount, "edge rule")
	}
	return strings.Join(out, ", ")
}
