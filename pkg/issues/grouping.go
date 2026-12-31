// Package issues normalizes failure evidence and defines versioned grouping.
// It has no transport or persistence dependencies.
package issues

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/redact"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const (
	// GroupingVersion is the unchanged default for existing reporters and groups.
	GroupingVersion            = 1
	FailureSiteStrategy        = "failure-site-v1"
	FailureSiteGroupingVersion = 2
	CauseStrategy              = "cause-chain-v1"
	CauseGroupingVersion       = 3
	// HTTPStatusStrategy groups gateway-observed HTTP 5xx responses by status
	// and error class only, across routes and methods: one failing handler or
	// backend is one issue, not one per path (prod hunt r118). The routes stay
	// on each event; split rules separate a route that really differs.
	HTTPStatusStrategy        = "http-status-v1"
	HTTPStatusGroupingVersion = 4
	// RuntimeStrategy groups platform-observed runtime failures (an OOM kill,
	// a failed boot, a liveness failure, a restart-loop park) by kind only:
	// one issue per app and kind across deployments, so a failure that comes
	// back in a later release regresses (ADR-20261215205834).
	RuntimeStrategy        = "runtime-v1"
	RuntimeGroupingVersion = 5
	// BrowserStrategy groups errors a page reported. Its own version keeps
	// them out of every issue the server side reported: anyone holding the
	// public key can send them.
	BrowserStrategy        = "browser-v1"
	BrowserGroupingVersion = 6
)

// GroupingVersionFor must be called with a successfully normalized event.
func GroupingVersionFor(in api.IssueEvent) int {
	if in.GroupingStrategy == BrowserStrategy {
		return BrowserGroupingVersion
	}
	if in.GroupingStrategy == RuntimeStrategy {
		return RuntimeGroupingVersion
	}
	if in.GroupingStrategy == HTTPStatusStrategy {
		return HTTPStatusGroupingVersion
	}
	if in.GroupingStrategy == CauseStrategy {
		return CauseGroupingVersion
	}
	if in.GroupingStrategy == FailureSiteStrategy {
		return FailureSiteGroupingVersion
	}
	return GroupingVersion
}

var unstableValue = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f-]{27,}\b|\b[0-9]+\b`)
var traceIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var spanIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// Normalize rejects invalid envelopes and sanitizes all persisted text before
// deriving a fingerprint. Full request bodies, locals, and arbitrary tags are
// deliberately absent from the envelope.
func Normalize(in api.IssueEvent, now time.Time, limits api.IssueLimits) (api.IssueEvent, string, string, error) {
	if in.Symbolication != nil {
		return in, "", "", errors.New("symbolication is read-only evidence")
	}
	if in.SourceKind == api.IssueSourceBrowser {
		return in, "", "", errors.New("browser evidence is accepted only from a browser key")
	}
	return normalizeEvent(in, now, limits)
}

// normalizeEvent is Normalize for events the server built: NormalizeBrowser
// reports what the source maps showed.
func normalizeEvent(in api.IssueEvent, now time.Time, limits api.IssueLimits) (api.IssueEvent, string, string, error) {
	// Normalization mutates nested slices, so the grouping-stable pass works
	// on its own copy of the submitted event.
	stable, cloneErr := cloneIssueEvent(in)
	out, fingerprint, title, err := normalize(in, now, limits, false)
	if err != nil || cloneErr != nil {
		return out, fingerprint, title, err
	}
	// Fingerprint from text redacted the way grouping always has, so newer
	// redaction rules and display-only cleanup never split existing issues.
	if _, stableFingerprint, _, stableErr := normalize(stable, now, limits, true); stableErr == nil {
		fingerprint = stableFingerprint
	}
	return out, fingerprint, title, nil
}

func cloneIssueEvent(in api.IssueEvent) (api.IssueEvent, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return in, err
	}
	var out api.IssueEvent
	err = json.Unmarshal(raw, &out)
	return out, err
}

// normalize validates and sanitizes an event. groupingStable redacts with
// the rule set fingerprints were defined over and keeps the exception type
// as reported, for computing the fingerprint only.
func normalize(in api.IssueEvent, now time.Time, limits api.IssueLimits, groupingStable bool) (api.IssueEvent, string, string, error) {
	if _, err := uuid.Parse(in.EventID); err != nil {
		return in, "", "", errors.New("event_id must be a UUID")
	}
	switch {
	case in.OccurredAt.IsZero():
		return in, "", "", errors.New("occurred_at is required (an RFC 3339 timestamp)")
	case in.OccurredAt.After(now.Add(api.IssueMaxClockSkew)):
		return in, "", "", fmt.Errorf("occurred_at is more than %s in the future; check the reporter's clock", api.IssueMaxClockSkew)
	case in.OccurredAt.Before(now.AddDate(0, 0, -limits.RetentionDays)):
		return in, "", "", fmt.Errorf("occurred_at is older than the plan's %d-day issue retention", limits.RetentionDays)
	}
	if in.SourceKind == "" {
		in.SourceKind = "exception"
	}
	switch in.SourceKind {
	case "exception", "http", "runtime", "worker", api.IssueSourceBrowser:
	default:
		return in, "", "", errors.New("invalid source_kind")
	}
	if (in.SourceKind == api.IssueSourceBrowser) != (in.GroupingStrategy == BrowserStrategy) || (in.Browser != nil && in.SourceKind != api.IssueSourceBrowser) {
		return in, "", "", errors.New("browser evidence is accepted only from a browser key")
	}
	if in.TraceID != "" && (!traceIDPattern.MatchString(in.TraceID) || strings.Trim(in.TraceID, "0") == "") {
		return in, "", "", errors.New("invalid trace_id")
	}
	switch in.GroupingStrategy {
	case "", "legacy", FailureSiteStrategy, CauseStrategy, BrowserStrategy:
	case HTTPStatusStrategy:
		if in.SourceKind != "http" || in.HTTPStatus < 500 || in.HTTPStatus > 599 {
			return in, "", "", errors.New("http-status-v1 requires source_kind http and a 5xx http_status")
		}
	case RuntimeStrategy:
		if in.SourceKind != "runtime" || !IsRuntimeFailureType(in.ExceptionType) {
			return in, "", "", errors.New("runtime-v1 requires source_kind runtime and a runtime failure exception_type")
		}
	default:
		return in, "", "", errors.New("invalid grouping_strategy")
	}
	switch in.FrameOrder {
	case "", "newest-first", "oldest-first":
	default:
		return in, "", "", errors.New("invalid frame_order")
	}
	if in.SymbolicationStrategy != "" && (in.SymbolicationStrategy != DeploymentSourceMapStrategy || (in.GroupingStrategy != FailureSiteStrategy && in.GroupingStrategy != CauseStrategy)) {
		return in, "", "", errors.New("deployment-source-maps-v1 requires failure-site-v1 or cause-chain-v1")
	}
	if len(in.ErrorCode) > api.IssueMaxTypeBytes || !utf8.ValidString(in.ErrorCode) {
		return in, "", "", errors.New("error_code must be bounded UTF-8 text")
	}
	if in.SpanID != "" && (!spanIDPattern.MatchString(in.SpanID) || strings.Trim(in.SpanID, "0") == "") {
		return in, "", "", errors.New("invalid span_id")
	}
	if len(in.RequestID) > api.IssueMaxTypeBytes || !utf8.ValidString(in.RequestID) {
		return in, "", "", errors.New("request_id must be bounded UTF-8 text")
	}
	if in.InvocationID != "" {
		if _, err := uuid.Parse(in.InvocationID); err != nil {
			return in, "", "", errors.New("invocation_id must be a UUID")
		}
	}
	if len(in.ExceptionType) > api.IssueMaxTypeBytes || len(in.Route) > api.IssueMaxTypeBytes || len(in.FingerprintOverride) > api.IssueMaxTypeBytes || len(in.Frames) > api.IssueMaxFrames {
		return in, "", "", errors.New("exception type, route, fingerprint, or frame count exceeds the limit")
	}
	if in.HTTPStatus != 0 && (in.HTTPStatus < 400 || in.HTTPStatus > 599) {
		return in, "", "", errors.New("http_status must be 400..599")
	}
	if strings.TrimSpace(in.ExceptionType) == "" {
		return in, "", "", errors.New("exception_type is required")
	}
	in.Redactions = nil
	sanitize := func(value string, cap int) string {
		// PostgreSQL text and jsonb reject U+0000, even when JSON-escaped.
		// Preserve the surrounding evidence without making the event a
		// permanently retrying poison pill for reporter queues.
		value = strings.ReplaceAll(strings.ToValidUTF8(value, ""), "\x00", "\uFFFD")
		redactor := redact.New(cap)
		if groupingStable {
			redactor = redact.NewGroupingStable(cap)
		}
		value, names := redactor.Apply(value)
		in.Redactions = append(in.Redactions, names...)
		return value
	}
	if groupingStable {
		in.ExceptionType = sanitize(strings.TrimSpace(in.ExceptionType), api.IssueMaxTypeBytes)
	} else {
		in.ExceptionType = sanitize(singleLine(in.ExceptionType), api.IssueMaxTypeBytes)
	}
	in.Message = sanitize(in.Message, api.IssueMessageMaxBytes)
	in.StackTrace = sanitize(in.StackTrace, api.IssueStackMaxBytes)
	in.Route = sanitize(in.Route, api.IssueMaxTypeBytes)
	// A canonical UUID is structured request identity. Its numeric segments
	// can match the card scrubber, which would break request-audit attribution.
	// Other opaque request context still passes through the PII scrubber.
	requestUUID, requestUUIDErr := uuid.Parse(in.RequestID)
	if requestUUIDErr != nil || !strings.EqualFold(requestUUID.String(), in.RequestID) {
		in.RequestID = sanitize(in.RequestID, api.IssueMaxTypeBytes)
	}
	in.FingerprintOverride = sanitize(in.FingerprintOverride, api.IssueMaxTypeBytes)
	in.ErrorCode = sanitize(strings.TrimSpace(in.ErrorCode), api.IssueMaxTypeBytes)
	if in.Browser != nil {
		browser := *in.Browser
		browser.UserID = boundedContextText(browser.UserID, api.IssueBrowserUserIDMaxBytes, sanitize)
		in.Browser = &browser
	}
	if err := normalizeContext(&in, sanitize); err != nil {
		return in, "", "", err
	}
	// Validate breadcrumb times against the reported occurrence before
	// clamping accepted future timestamps for alert-window evaluation.
	if in.OccurredAt.After(now) {
		in.OccurredAt = now
	}
	in.Frames = append([]api.IssueFrame(nil), in.Frames...)
	if len(in.Frames) == 0 {
		if in.SymbolicationStrategy == DeploymentSourceMapStrategy {
			var order string
			in.Frames, order = parseStack(in.StackTrace, true, true)
			if in.FrameOrder == "" {
				in.FrameOrder = order
			}
		} else if in.GroupingStrategy == FailureSiteStrategy || in.GroupingStrategy == CauseStrategy {
			var order string
			in.Frames, order = parseFailureSiteStack(in.StackTrace)
			if in.FrameOrder == "" {
				in.FrameOrder = order
			}
		} else {
			in.Frames = ParseStack(in.StackTrace)
		}
	}
	for i := range in.Frames {
		f := &in.Frames[i]
		if f.Line < 0 || f.Column < 0 || f.Column > api.IssueFrameCoordinateMax || !utf8.ValidString(f.File) || !utf8.ValidString(f.Function) {
			return in, "", "", errors.New("invalid stack frame")
		}
		f.File = sanitize(f.File, api.IssueMaxFrameBytes)
		f.Function = sanitize(f.Function, api.IssueMaxFrameBytes)
	}
	if err := normalizeCauses(&in, sanitize); err != nil {
		return in, "", "", err
	}
	sort.Strings(in.Redactions)
	in.Redactions = compactRedactions(in.Redactions)
	fingerprint, title := groupingResult(in)
	return in, fingerprint, title, nil
}

// singleLine folds line breaks, tabs and other control characters into
// single spaces: exception types and titles are one-line labels in lists,
// tables and notifications (Issues hunt r117).
func singleLine(value string) string {
	var b strings.Builder
	space := false
	for _, r := range value {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

func groupingResult(in api.IssueEvent) (string, string) {
	decision := decideGrouping(in, GroupingVersionFor(in))
	fingerprint := groupingFingerprint(decision.parts, decision.explanation.GroupingVersion)
	title := in.ExceptionType
	if in.Message != "" {
		title += ": " + in.Message
	}
	if in.SourceKind == "http" && in.HTTPStatus != 0 {
		title = httpIssueTitle(in)
	}
	if in.GroupingStrategy == RuntimeStrategy {
		title = runtimeIssueTitle(in)
	}
	title, _ = redact.New(api.IssueMessageMaxBytes).Apply(singleLine(title))
	// Redaction and its truncation marker can expand the output past the
	// database title limit even when each submitted field is within bounds.
	title = safetext.Truncate(title, api.IssueMessageMaxBytes)
	return fingerprint, title
}

// boundedMappedFrame bounds the JSON representation as well as the UTF-8
// string. A source map may repeat control characters across hundreds of
// frames, and JSON escaping can otherwise multiply the stored payload.
func boundedMappedFrame(value string) string {
	used := 2 // JSON string quotes
	for i, r := range value {
		n := utf8.RuneLen(r)
		switch r {
		case '"', '\\', '\b', '\f', '\n', '\r', '\t':
			n = 2
		case '<', '>', '&', '\u2028', '\u2029':
			n = 6
		default:
			if r < 0x20 {
				n = 6
			}
		}
		if used+n > api.IssueMaxFrameBytes {
			return value[:i]
		}
		used += n
	}
	return value
}

// NormalizeSymbolicated sanitizes newly mapped frame text without validating or
// truncating the already normalized envelope a second time. Redaction can
// expand a valid input beyond its original input limit.
func NormalizeSymbolicated(original, mapped api.IssueEvent) (api.IssueEvent, string, string, error) {
	if len(original.Frames) != len(mapped.Frames) || len(original.Causes) != len(mapped.Causes) {
		return original, "", "", errors.New("symbolication changed issue frame structure")
	}
	out := original
	out.Redactions = append([]string(nil), original.Redactions...)
	sanitize := func(value string) string {
		value = strings.ReplaceAll(strings.ToValidUTF8(value, ""), "\x00", "\uFFFD")
		value, names := redact.New(api.IssueMaxFrameBytes).Apply(value)
		out.Redactions = append(out.Redactions, names...)
		return boundedMappedFrame(value)
	}
	frames := func(before, after []api.IssueFrame) ([]api.IssueFrame, error) {
		if len(before) != len(after) {
			return nil, errors.New("symbolication changed issue frame structure")
		}
		result := append([]api.IssueFrame(nil), after...)
		for i := range result {
			f := &result[i]
			if f.Line < 0 || f.Column < 0 || f.Column > api.IssueFrameCoordinateMax || !utf8.ValidString(f.File) || !utf8.ValidString(f.Function) {
				return nil, errors.New("invalid symbolicated stack frame")
			}
			if f.File != before[i].File {
				f.File = sanitize(f.File)
			}
			if f.Function != before[i].Function {
				f.Function = sanitize(f.Function)
			}
		}
		return result, nil
	}
	var err error
	out.Frames, err = frames(original.Frames, mapped.Frames)
	if err != nil {
		return original, "", "", err
	}
	out.Causes = append([]api.IssueCause(nil), original.Causes...)
	for i := range out.Causes {
		out.Causes[i].Frames, err = frames(original.Causes[i].Frames, mapped.Causes[i].Frames)
		if err != nil {
			return original, "", "", err
		}
	}
	sort.Strings(out.Redactions)
	out.Redactions = compactRedactions(out.Redactions)
	fingerprint, title := groupingResult(out)
	return out, fingerprint, title, nil
}

// PayloadDigest makes an exact retry idempotent while rejecting an event-ID
// reuse with a different submitted envelope. It never exposes submitted text.
func PayloadDigest(in api.IssueEvent) string {
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RegressionClockSkew is how far a reporter's clock may run behind apid's
// before an occurrence after the resolution reads as late delivery (r125: an
// event 35 ms "before" resolved_at did not regress the issue).
const RegressionClockSkew = api.IssueRegressionClockSkew

// Recurs excludes late delivery and occurrences from older, co-serving releases.
func Recurs(issue api.Issue, deployment string, occurred time.Time, newerRelease ...bool) bool {
	sameOrNewer := deployment == issue.FixedDeploymentID || (len(newerRelease) > 0 && newerRelease[0])
	return issue.State == "resolved" && issue.ResolvedAt != nil && occurred.After(issue.ResolvedAt.Add(-RegressionClockSkew)) && sameOrNewer
}

// Preserve source directories so two same-named modules cannot collapse.
// Strip only documented container/build roots; use an override for other roots.
func groupingPath(file string) string {
	file = path.Clean(strings.ReplaceAll(strings.TrimPrefix(file, "file://"), "\\", "/"))
	if strings.HasPrefix(file, "/build/") {
		if _, rest, ok := strings.Cut(strings.TrimPrefix(file, "/build/"), "/"); ok {
			return rest
		}
	}
	for _, root := range []string{"/app/", "/workspace/", "/var/task/"} {
		if strings.HasPrefix(file, root) {
			return strings.TrimPrefix(file, root)
		}
	}
	return strings.TrimPrefix(file, "./")
}
func compactRedactions(in []string) []string {
	out := in[:0]
	for _, name := range in {
		if len(out) == 0 || out[len(out)-1] != name {
			out = append(out, name)
		}
	}
	return out
}
