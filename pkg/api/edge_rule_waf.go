package api

import (
	"fmt"
	"slices"
	"strings"
)

// kind=waf modes (ADR-831). Every mode samples requests off the request path
// with the full rule set and reports detections. Warn and block also check
// headers and URI in-path with a smaller rule set at paranoia level 1
// (amendment 4): warn tags a detected request's response with X-WAF-Warning,
// block answers it with 403. Request bodies are never blocked.
const (
	EdgeWAFModeObserve = "observe"
	EdgeWAFModeWarn    = "warn"
	EdgeWAFModeBlock   = "block"
)

// EdgeWAFCRSRuleIDMin and EdgeWAFCRSRuleIDMax bound the OWASP Core Rule Set
// ID range. Exclusions outside it cannot name a CRS rule.
const (
	EdgeWAFCRSRuleIDMin = 900000
	EdgeWAFCRSRuleIDMax = 999999
)

// EdgeRuleWAFAction is the kind=waf payload (ADR-831 step 1). The rule's
// match host/path/methods select which requests are inspected with the
// OWASP Core Rule Set; the action tunes how a detection is scored.
type EdgeRuleWAFAction struct {
	// Mode is observe (default), warn, or block. Warn and block check
	// headers and URI in-path and require paranoia_level 1.
	Mode string `json:"mode,omitempty"`
	// ParanoiaLevel selects CRS paranoia level 1 or 2. Zero applies 1.
	ParanoiaLevel int `json:"paranoia_level,omitempty"`
	// AnomalyThreshold is the inbound anomaly score at which a request
	// counts as a detection. Zero applies the CRS default of 5.
	AnomalyThreshold int `json:"anomaly_threshold,omitempty"`
	// ExcludeRuleIDs lists CRS rule IDs whose matches do not count
	// toward the score, for known false positives on this route.
	ExcludeRuleIDs []int `json:"exclude_rule_ids,omitempty"`
	// ExcludeFields leave a CRS rule out of scoring for one request field,
	// on one path (ADR-831 amendment 30).
	ExcludeFields []EdgeWAFFieldExclusion `json:"exclude_fields,omitempty"`
	// InspectBodyBytes is how much of the request body is inspected.
	// Larger and streaming bodies are inspected up to this prefix only.
	// Zero applies EdgeWAFDefaultInspectBodyBytes.
	InspectBodyBytes int `json:"inspect_body_bytes,omitempty"`
	// GraphQLPaths are request paths served by a GraphQL endpoint, besides
	// /graphql and /api/graphql: checks there score a GraphQL request's
	// values, not its query text (ADR-831 amendment 26). Exact decoded
	// paths; trailing slashes are ignored.
	GraphQLPaths []string `json:"graphql_paths,omitempty"`
}

// Validate applies the ADR-831 defaults and bounds, mutating the receiver so
// the stored row carries effective values.
func (a *EdgeRuleWAFAction) Validate() *Problem {
	if a == nil {
		return ErrValidation("waf action is required")
	}
	if a.Mode == "" {
		a.Mode = EdgeWAFModeObserve
	}
	if a.Mode != EdgeWAFModeObserve && a.Mode != EdgeWAFModeWarn && a.Mode != EdgeWAFModeBlock {
		return ErrValidation(fmt.Sprintf(
			"waf action: mode must be one of observe, warn, block (got %q)", a.Mode))
	}
	if a.ParanoiaLevel == 0 {
		a.ParanoiaLevel = EdgeWAFDefaultParanoiaLevel
	}
	if a.ParanoiaLevel < 1 || a.ParanoiaLevel > MaxEdgeWAFParanoiaLevel {
		return ErrValidation(fmt.Sprintf(
			"waf action: paranoia_level must be in 1..%d (got %d)",
			MaxEdgeWAFParanoiaLevel, a.ParanoiaLevel))
	}
	if a.Mode != EdgeWAFModeObserve && a.ParanoiaLevel != 1 {
		return ErrValidation(fmt.Sprintf(
			"waf action: mode %q checks requests in-path at paranoia_level 1 only (got %d); use observe for level 2",
			a.Mode, a.ParanoiaLevel))
	}
	if a.AnomalyThreshold == 0 {
		a.AnomalyThreshold = EdgeWAFDefaultAnomalyThreshold
	}
	if a.AnomalyThreshold < 1 || a.AnomalyThreshold > MaxEdgeWAFAnomalyThreshold {
		return ErrValidation(fmt.Sprintf(
			"waf action: anomaly_threshold must be in 1..%d (got %d)",
			MaxEdgeWAFAnomalyThreshold, a.AnomalyThreshold))
	}
	if a.InspectBodyBytes == 0 {
		a.InspectBodyBytes = EdgeWAFDefaultInspectBodyBytes
	}
	if a.InspectBodyBytes < 1 || a.InspectBodyBytes > MaxEdgeWAFInspectBodyBytes {
		return ErrValidation(fmt.Sprintf(
			"waf action: inspect_body_bytes must be in 1..%d (got %d)",
			MaxEdgeWAFInspectBodyBytes, a.InspectBodyBytes))
	}
	if p := a.validateGraphQLPaths(); p != nil {
		return p
	}
	if p := a.validateFieldExclusions(); p != nil {
		return p
	}
	return a.validateExclusions()
}

// ValidateForPlan refuses settings plan does not include: paranoia level 2
// below Pro (ADR-831 amendment 31). stored is the level the rule already has,
// 0 for a new one: a rule kept through a downgrade may keep it, so its other
// settings stay editable; the gateway runs it at the plan's level.
func (a *EdgeRuleWAFAction) ValidateForPlan(plan Plan, stored int) *Problem {
	if limit := EdgeWAFLimitsFor(plan).MaxParanoiaLevel; a.ParanoiaLevel > limit && a.ParanoiaLevel != stored {
		return ErrValidation(fmt.Sprintf(
			"waf action: paranoia_level %d is on the Pro plan and above; the %s plan allows up to %d",
			a.ParanoiaLevel, plan, limit))
	}
	return nil
}

func (a *EdgeRuleWAFAction) validateGraphQLPaths() *Problem {
	if len(a.GraphQLPaths) > MaxEdgeWAFGraphQLPaths {
		return ErrValidation(fmt.Sprintf(
			"waf action: graphql_paths holds at most %d paths (got %d)", MaxEdgeWAFGraphQLPaths, len(a.GraphQLPaths)))
	}
	for i, p := range a.GraphQLPaths {
		if !strings.HasPrefix(p, "/") || len(p) > MaxEdgeWAFGraphQLPathBytes || strings.ContainsAny(p, "?#*%") ||
			strings.ContainsFunc(p, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
			return ErrValidation(fmt.Sprintf(
				"waf action: graphql_paths entry %q must be an exact decoded path starting with / (no query, fragment, wildcard, %%-escape or white space), at most %d bytes",
				p, MaxEdgeWAFGraphQLPathBytes))
		}
		a.GraphQLPaths[i] = edgeWAFGraphQLPathKey(p)
	}
	slices.Sort(a.GraphQLPaths)
	a.GraphQLPaths = slices.Compact(a.GraphQLPaths)
	return nil
}

// EdgeWAFGraphQLDefaultPaths are the paths a kind=waf rule treats as a
// GraphQL endpoint without graphql_paths (ADR-831 amendment 26).
var EdgeWAFGraphQLDefaultPaths = []string{"/graphql", "/api/graphql"}

// EdgeWAFGraphQLPath reports whether a request to path reaches a GraphQL
// endpoint: one of EdgeWAFGraphQLDefaultPaths or of the rule's
// graphql_paths. A trailing slash is ignored.
func EdgeWAFGraphQLPath(path string, configured []string) bool {
	key := edgeWAFGraphQLPathKey(path)
	return slices.Contains(EdgeWAFGraphQLDefaultPaths, key) || slices.Contains(configured, key)
}

func edgeWAFGraphQLPathKey(p string) string {
	// Requests reach the gateway's rules normalized (dot segments resolved,
	// duplicate slashes collapsed); configured paths are compared that way.
	if k := strings.TrimRight(NormalizeEdgeRequestPath(p), "/"); k != "" {
		return k
	}
	return "/"
}

func (a *EdgeRuleWAFAction) validateExclusions() *Problem {
	if len(a.ExcludeRuleIDs) > MaxEdgeWAFExcludedRules {
		return ErrValidation(fmt.Sprintf(
			"waf action: exclude_rule_ids holds at most %d rule IDs (got %d)",
			MaxEdgeWAFExcludedRules, len(a.ExcludeRuleIDs)))
	}
	for _, id := range a.ExcludeRuleIDs {
		if id < EdgeWAFCRSRuleIDMin || id > EdgeWAFCRSRuleIDMax {
			return ErrValidation(fmt.Sprintf(
				"waf action: exclude_rule_ids entry %d is not a CRS rule ID (%d..%d)",
				id, EdgeWAFCRSRuleIDMin, EdgeWAFCRSRuleIDMax))
		}
	}
	slices.Sort(a.ExcludeRuleIDs)
	a.ExcludeRuleIDs = slices.Compact(a.ExcludeRuleIDs)
	return nil
}
