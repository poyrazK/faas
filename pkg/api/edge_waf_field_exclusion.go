package api

// ADR-831 amendment 30: field exclusions. A kind=waf rule can leave one CRS
// rule out of scoring for one named request field, on one path, instead of
// everywhere the rule applies. The gateway applies them and the WAF review
// suggests them with the same matching, so what the review offers is what
// the check then skips.

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// EdgeWAFFieldExclusion leaves CRS rule RuleID out of scoring when all it
// matched in a request is Field.
type EdgeWAFFieldExclusion struct {
	RuleID int `json:"rule_id"`
	// Field is a location as detections report it (ADR-831 amendment 27):
	// ARGS:json.body, REQUEST_HEADERS:x-api-version or
	// REQUEST_COOKIES:prefs. A "*" segment of the name stands for an array
	// index (ARGS:json.items.*.note).
	Field string `json:"field"`
	// Path is the decoded request path the exclusion covers, or empty for
	// every path the rule covers. An "{id}" segment stands for an id, as in
	// the WAF review.
	Path string `json:"path,omitempty"`
}

// edgeWAFFieldVariables are the parts of a request a field exclusion may
// name. A whole body or URL is not a field: excluding it would be excluding
// the CRS rule.
var edgeWAFFieldVariables = []string{"ARGS", "REQUEST_HEADERS", "REQUEST_COOKIES"}

func (x *EdgeWAFFieldExclusion) validate() *Problem {
	if x.RuleID < EdgeWAFCRSRuleIDMin || x.RuleID > EdgeWAFCRSRuleIDMax {
		return ErrValidation(fmt.Sprintf("waf action: exclude_fields rule_id %d is not a CRS rule ID (%d..%d)",
			x.RuleID, EdgeWAFCRSRuleIDMin, EdgeWAFCRSRuleIDMax))
	}
	field, ok := EdgeWAFExclusionField(x.Field)
	if !ok {
		return ErrValidation(fmt.Sprintf(
			"waf action: exclude_fields field %q must name one field as detections do: ARGS:<name>, REQUEST_HEADERS:<name> or REQUEST_COOKIES:<name>, "+
				"with a name of at most %d letters, digits and ._-[]/@ (* for an array index)", x.Field, EdgeWAFMatchLocationKeyMaxBytes))
	}
	x.Field = field
	if x.Path == "" {
		return nil
	}
	if !validEdgeWAFExclusionPath(x.Path) {
		return ErrValidation(fmt.Sprintf(
			"waf action: exclude_fields path %q must be a decoded path starting with / (no query, wildcard, %%-escape, dot segment or white space; {id} stands for an id), at most %d bytes",
			x.Path, MaxEdgeWAFExclusionPathBytes))
	}
	x.Path = trimEdgeWAFExclusionPath(x.Path)
	return nil
}

func compareEdgeWAFFieldExclusions(a, b EdgeWAFFieldExclusion) int {
	return cmp.Or(cmp.Compare(a.RuleID, b.RuleID), strings.Compare(a.Field, b.Field), strings.Compare(a.Path, b.Path))
}

func (a *EdgeRuleWAFAction) validateFieldExclusions() *Problem {
	if len(a.ExcludeFields) > MaxEdgeWAFExcludedFields {
		return ErrValidation(fmt.Sprintf("waf action: exclude_fields holds at most %d entries (got %d)",
			MaxEdgeWAFExcludedFields, len(a.ExcludeFields)))
	}
	for i := range a.ExcludeFields {
		if p := a.ExcludeFields[i].validate(); p != nil {
			return p
		}
	}
	slices.SortFunc(a.ExcludeFields, compareEdgeWAFFieldExclusions)
	a.ExcludeFields = slices.Compact(a.ExcludeFields)
	return nil
}

// EdgeWAFExclusionField returns the field a match location names, in the
// form exclusions compare: array indexes read as "*", header names in lower
// case. False when the location is not one named field.
func EdgeWAFExclusionField(location string) (string, bool) {
	variable, name, _ := strings.Cut(location, ":")
	// Rules that look at one of them name query and body arguments apart.
	if variable == "ARGS_GET" || variable == "ARGS_POST" {
		variable = "ARGS"
	}
	if name == "" || len(name) > EdgeWAFMatchLocationKeyMaxBytes || !slices.Contains(edgeWAFFieldVariables, variable) {
		return "", false
	}
	if variable == "REQUEST_HEADERS" {
		name = strings.ToLower(name)
	}
	segs := strings.Split(name, ".")
	for i, seg := range segs {
		switch {
		case seg == "*":
		case !edgeWAFFieldNameChars(seg):
			return "", false
		case variable == "ARGS" && i > 0 && edgeWAFAllDigits(seg):
			segs[i] = "*"
		}
	}
	return variable + ":" + strings.Join(segs, "."), true
}

func edgeWAFFieldNameChars(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_-[]/@", r)
	})
}

func edgeWAFAllDigits(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < '0' || r > '9' })
}

// EdgeWAFExclusionPath decodes the path of a request URI for comparison with
// an exclusion's path. False when the path has a form apps and proxies read
// differently (an encoded slash, a dot segment, a ";" parameter): an
// exclusion with a path never covers such a request, so spelling an excluded
// path another way cannot carry the exclusion to a different route.
func EdgeWAFExclusionPath(uri string) (string, bool) {
	raw, _, _ := strings.Cut(uri, "?")
	if len(raw) > 3*MaxEdgeWAFExclusionPathBytes {
		return "", false
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return "", false
	}
	p, err := url.PathUnescape(raw)
	if err != nil || !validEdgeWAFExclusionPath(p) {
		return "", false
	}
	return trimEdgeWAFExclusionPath(p), true
}

func validEdgeWAFExclusionPath(p string) bool {
	return strings.HasPrefix(p, "/") && len(p) <= MaxEdgeWAFExclusionPathBytes && !strings.ContainsAny(p, `?#*%;\`) &&
		!strings.ContainsFunc(p, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '\uFFFD' }) &&
		NormalizeEdgeRequestPath(p) == p
}

func trimEdgeWAFExclusionPath(p string) string {
	if p = strings.TrimRight(p, "/"); p == "" {
		return "/"
	}
	return p
}

// coversPath reports whether the exclusion covers path, a value
// EdgeWAFExclusionPath or EdgeWAFReviewPath returned.
func (x EdgeWAFFieldExclusion) coversPath(path string) bool {
	if x.Path == "" || x.Path == path {
		return true
	}
	want, got := strings.Split(x.Path, "/"), strings.Split(path, "/")
	return slices.EqualFunc(want, got, func(w, g string) bool { return w == g || (w == "{id}" && edgeWAFIDLikeSegment(g)) })
}

// EdgeWAFFieldExclusionsFor returns the exclusions that apply to a request
// to uri.
func EdgeWAFFieldExclusionsFor(exclusions []EdgeWAFFieldExclusion, uri string) []EdgeWAFFieldExclusion {
	if len(exclusions) == 0 {
		return nil
	}
	path, ok := EdgeWAFExclusionPath(uri)
	var out []EdgeWAFFieldExclusion
	for _, x := range exclusions {
		if x.Path == "" || (ok && x.coversPath(path)) {
			out = append(out, x)
		}
	}
	return out
}

// EdgeWAFFieldExcluded reports whether exclusions, already limited to the
// request's path, leave crs out of scoring when it matched location.
func EdgeWAFFieldExcluded(exclusions []EdgeWAFFieldExclusion, crs int, location string) bool {
	field, ok := EdgeWAFExclusionField(location)
	return ok && slices.ContainsFunc(exclusions, func(x EdgeWAFFieldExclusion) bool { return x.RuleID == crs && x.Field == field })
}

// Covers reports whether x makes other unnecessary: the same CRS rule and
// field, on other's path or on every path.
func (x EdgeWAFFieldExclusion) Covers(other EdgeWAFFieldExclusion) bool {
	return x.RuleID == other.RuleID && x.Field == other.Field && x.coversPath(other.Path)
}

// EdgeWAFReviewPath reads id-like path segments as {id} so one endpoint's
// detections group together.
func EdgeWAFReviewPath(path string) string {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if edgeWAFIDLikeSegment(seg) {
			segs[i] = "{id}"
		}
	}
	return strings.Join(segs, "/")
}

// edgeWAFIDLikeSegment reports a number, a UUID, hex of 16 or more characters with
// a digit, or a token of 20 or more letters and digits that has both.
// Segments with other characters, such as file names, are kept.
func edgeWAFIDLikeSegment(seg string) bool {
	if seg == "" {
		return false
	}
	if len(seg) == 36 {
		if _, err := uuid.Parse(seg); err == nil {
			return true
		}
	}
	digits, letters, hex := 0, 0, true
	for _, c := range seg {
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			letters++
		case c >= 'g' && c <= 'z', c >= 'G' && c <= 'Z':
			letters++
			hex = false
		case c == '-' || c == '_':
			hex = false
		default:
			return false
		}
	}
	switch {
	case digits == len(seg):
		return true
	case hex && len(seg) >= 16 && digits > 0:
		return true
	default:
		return len(seg) >= 20 && digits > 0 && letters > 0
	}
}
