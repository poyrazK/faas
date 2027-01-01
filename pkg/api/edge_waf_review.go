package api

import (
	"slices"
	"strconv"
	"time"
)

// ADR-831 amendment 13: the WAF false-positive review. An app's sampled WAF
// detections (amendment 5) grouped by edge rule, CRS rule and path, each
// group assessed, so a customer (and an operator running the W4 review of
// ADR-20261024082000) can tell a false positive from an attack and exclude
// the rule in one step.

// Assessments of an EdgeWAFReviewGroup.
const (
	// EdgeWAFReviewLikelyFalsePositive: a documented false positive
	// (api.EdgeWAFKnownFalsePositive) sent as real users send it, and not
	// shell commands unless all are in one body or query field (ADR-831
	// amendments 29 and 30). Spread across clients alone is not
	// enough (ADR-831 amendment 21).
	EdgeWAFReviewLikelyFalsePositive = "likely_false_positive"
	// EdgeWAFReviewLikelyAttack: most detections came from clients flagged
	// on many paths, which is how scanners behave.
	EdgeWAFReviewLikelyAttack = "likely_attack"
	// EdgeWAFReviewUndecided: everything else, including groups spread
	// across clients like a false positive; read the examples.
	EdgeWAFReviewUndecided = "review"
	// EdgeWAFReviewExcluded: the rule already excludes this CRS rule; the
	// detections came before the exclusion.
	EdgeWAFReviewExcluded = "excluded"
)

// EdgeWAFReviewResponse is GET /v1/apps/{slug}/edge-rules/waf-review.
// Scanned counts the detection events read; Truncated reports that the
// window held more than a review reads (EdgeWAFReviewMaxEvents per outcome,
// newest first), so its oldest detections were left out. Detections are
// sampled (10 per rule per minute per gateway), so counts are lower bounds.
type EdgeWAFReviewResponse struct {
	Since     time.Time            `json:"since"`
	Scanned   int                  `json:"scanned"`
	Truncated bool                 `json:"truncated"`
	Groups    []EdgeWAFReviewGroup `json:"groups"`
}

// EdgeWAFReviewGroup is one edge rule's detections by one CRS rule in one
// field on one path. Path is the request path with id-like segments (numbers, UUIDs,
// long hex or tokens) read as {id}, so /orders/17 and /orders/18 group
// together. Clients counts distinct client IPs; TopClientPercent is the
// share of the group's detections from its busiest client, and
// ScannerPercent the share from clients flagged on
// EdgeWAFReviewScannerPaths or more paths in the window. RequestIDs are the
// newest examples. KnownFalsePositive names the documented legitimate
// traffic this CRS rule flags (docs/security.md), and Excluded reports that
// the rule excludes it now.
type EdgeWAFReviewGroup struct {
	RuleID    string `json:"rule_id"`
	RuleName  string `json:"rule_name,omitempty"`
	RuleMode  string `json:"rule_mode,omitempty"`
	CRSRuleID int    `json:"crs_rule_id"`
	Category  string `json:"category"`
	Path      string `json:"path"`
	// Field is the one request field every detection of the group matched
	// (ARGS:json.body), or empty when a detection matched several or none
	// is named. SuggestedExclusion is the exclusion limited to that field
	// and path (ADR-831 amendment 30); absent when either is not known.
	Field              string                 `json:"field,omitempty"`
	SuggestedExclusion *EdgeWAFFieldExclusion `json:"suggested_exclusion,omitempty"`
	Events             int                    `json:"events"`
	Detected           int                    `json:"detected"`
	Warned             int                    `json:"warned"`
	Blocked            int                    `json:"blocked"`
	Clients            int                    `json:"clients"`
	TopClientPercent   int                    `json:"top_client_percent"`
	ScannerPercent     int                    `json:"scanner_percent"`
	// Networks counts the distinct /24 (IPv6 /48) networks of the group's
	// clients; OtherSignatureClients how many of them also tripped a CRS
	// rule outside the catalog, or catalog rules of another kind (SQL text,
	// HTML, GraphQL, shell commands), in the window (amendment 25).
	Networks              int       `json:"networks"`
	OtherSignatureClients int       `json:"other_signature_clients"`
	FirstSeen             time.Time `json:"first_seen"`
	LastSeen              time.Time `json:"last_seen"`
	RequestIDs            []string  `json:"request_ids"`
	KnownFalsePositive    string    `json:"known_false_positive,omitempty"`
	Excluded              bool      `json:"excluded"`
	Assessment            string    `json:"assessment"`
	Reason                string    `json:"reason"`
}

// EdgeWAFExclusionsRequest is POST /v1/edge-rules/{id}/waf-exclusions: CRS
// rule IDs to add to and remove from a kind=waf rule's exclude_rule_ids.
// The rest of the rule's action, and its penalty, are kept.
type EdgeWAFExclusionsRequest struct {
	Add    []int `json:"add,omitempty"`
	Remove []int `json:"remove,omitempty"`
	// AddFields and RemoveFields change exclude_fields (ADR-831 amendment
	// 30): the CRS rule stays on for every other field and path.
	AddFields    []EdgeWAFFieldExclusion `json:"add_fields,omitempty"`
	RemoveFields []EdgeWAFFieldExclusion `json:"remove_fields,omitempty"`
}

// Validate checks every ID names a CRS rule and that the request changes
// something, and normalizes its field exclusions.
func (r *EdgeWAFExclusionsRequest) Validate() *Problem {
	if len(r.Add) == 0 && len(r.Remove) == 0 && len(r.AddFields) == 0 && len(r.RemoveFields) == 0 {
		return ErrValidation("add or remove at least one CRS rule ID or field exclusion")
	}
	for _, id := range r.Add {
		if slices.Contains(r.Remove, id) {
			return ErrValidation("CRS rule " + strconv.Itoa(id) + " is in both add and remove")
		}
	}
	for _, ids := range [][]int{r.Add, r.Remove} {
		if len(ids) > MaxEdgeWAFExcludedRules {
			return ErrValidation("at most " + strconv.Itoa(MaxEdgeWAFExcludedRules) + " CRS rule IDs per request")
		}
		for _, id := range ids {
			if id < EdgeWAFCRSRuleIDMin || id > EdgeWAFCRSRuleIDMax {
				return ErrValidation(strconv.Itoa(id) + " is not a CRS rule ID (" +
					strconv.Itoa(EdgeWAFCRSRuleIDMin) + ".." + strconv.Itoa(EdgeWAFCRSRuleIDMax) + ")")
			}
		}
	}
	return r.validateFields()
}

func (r *EdgeWAFExclusionsRequest) validateFields() *Problem {
	for _, xs := range [][]EdgeWAFFieldExclusion{r.AddFields, r.RemoveFields} {
		if len(xs) > MaxEdgeWAFExcludedFields {
			return ErrValidation("at most " + strconv.Itoa(MaxEdgeWAFExcludedFields) + " field exclusions per request")
		}
		for i := range xs {
			if p := xs[i].validate(); p != nil {
				return p
			}
		}
	}
	for _, x := range r.AddFields {
		if slices.Contains(r.RemoveFields, x) {
			return ErrValidation("CRS rule " + strconv.Itoa(x.RuleID) + " on " + x.Field + " is in both add_fields and remove_fields")
		}
	}
	return nil
}

// ExcludeCommand is the CLI command that applies g's narrowest known
// exclusion: its field and path, or the CRS rule for the whole WAF rule.
// Path and field come from requests, so they are quoted for a shell.
func (g EdgeWAFReviewGroup) ExcludeCommand() string {
	cmd := "gregale edge rule waf update " + g.RuleID + " --add " + strconv.Itoa(g.CRSRuleID)
	if x := g.SuggestedExclusion; x != nil {
		cmd += " --field " + shellQuoteArg(x.Field)
		if x.Path != "" {
			cmd += " --path " + shellQuoteArg(x.Path)
		}
	}
	return cmd
}

// EdgeWAFRuleCategory is the attack category of a CRS rule, from the rule
// file its ID falls in, in the vocabulary of gateway_waf_detections_total.
func EdgeWAFRuleCategory(id int) string {
	switch id / 1000 {
	case 911, 920, 921:
		return "protocol"
	case 913:
		return "scanner"
	case 922:
		return "multipart"
	case 930:
		return "lfi"
	case 931:
		return "rfi"
	case 932:
		return "rce"
	case 933:
		return "php"
	case 934:
		return "generic"
	case 941:
		return "xss"
	case 942:
		return "sqli"
	case 943:
		return "session_fixation"
	case 944:
		return "java"
	}
	return "other"
}

// EdgeWAFKnownFalsePositive names the legitimate traffic a CRS rule is known
// to flag at paranoia level 1 (ADR-831 amendment 6; the table in
// docs/security.md), or "". pkg/edgewaf's benign corpus pins exactly these
// rules (TestKnownFalsePositivesMatchBenignCorpus).
func EdgeWAFKnownFalsePositive(id int) string {
	switch id {
	case 942190:
		return "GraphQL query with a field named like a SQL function, such as user(id: 5)"
	case 942290:
		return "GraphQL request body"
	case 932235:
		return "GraphQL request body, or text with shell commands"
	case 942350:
		return "prose with SQL keywords after a semicolon"
	case 942100:
		return "content that is SQL, such as a docs search or a snippet"
	case 941160:
		return "content that is HTML, such as a CMS editor"
	case 932125, 932230, 932250, 932260:
		return "text with shell commands, such as a README or a code snippet"
	}
	return ""
}
