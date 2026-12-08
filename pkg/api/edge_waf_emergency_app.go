package api

// ADR-20261202210153 decision 6: the WAF emergency rules as an app's owner
// sees them, and per-app exclusions.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// EdgeWAFEmergencyAppRule is one active emergency rule as an app's owner sees
// it: never its SecLang, which would show how to step around it.
type EdgeWAFEmergencyAppRule struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Reference string `json:"reference"`
	// Mode is observe (matches are recorded) or block (matches get 403).
	Mode string `json:"mode"`
	// Excluded is true when the app's owner excluded the rule: it does not
	// run for this app.
	Excluded bool `json:"excluded"`
	// Observed and Blocked count the rule's matches on this app's requests
	// over the response's window, by what the match did
	// (ADR-20261202210153 amendment 3). Zero when Matches is not
	// "observed".
	Observed int64 `json:"observed"`
	Blocked  int64 `json:"blocked"`
}

// EdgeWAFEmergencyMatches* say whether a list's match counts were read:
// "observed", "unavailable" (the metrics store did not answer) or
// "not_configured" (none is set up).
const (
	EdgeWAFEmergencyMatchesObserved      = "observed"
	EdgeWAFEmergencyMatchesUnavailable   = "unavailable"
	EdgeWAFEmergencyMatchesNotConfigured = "not_configured"
)

// EdgeWAFEmergencyAppResponse is GET /v1/apps/{slug}/edge-rules/waf-emergency
// and the result of an exclude or include.
type EdgeWAFEmergencyAppResponse struct {
	AppID string                    `json:"app_id"`
	Rules []EdgeWAFEmergencyAppRule `json:"rules"`
	// Exclusions lists every rule the app excludes, including rules Gregale
	// has since retired.
	Exclusions    []string `json:"exclusions"`
	MaxExclusions int      `json:"max_exclusions"`
	// Window and Matches describe the rules' match counts: GET reads them
	// (?window=1h|24h|7d, default 24h); an exclude or include answers
	// without them.
	Window  string `json:"window,omitempty"`
	Matches string `json:"matches,omitempty"`
}

// EdgeWAFEmergencyAppView builds an app's view of the rule set: the rules in
// observe or block, marked when excluded.
func EdgeWAFEmergencyAppView(appID string, set EdgeWAFEmergencyRuleSet, exclusions []string) EdgeWAFEmergencyAppResponse {
	out := EdgeWAFEmergencyAppResponse{AppID: appID, Rules: []EdgeWAFEmergencyAppRule{}, Exclusions: []string{}, MaxExclusions: EdgeWAFEmergencyRulesMax}
	out.Exclusions = append(out.Exclusions, exclusions...)
	excluded := make(map[string]bool, len(exclusions))
	for _, id := range exclusions {
		excluded[id] = true
	}
	for _, r := range set.Rules {
		if !r.Active() {
			continue
		}
		out.Rules = append(out.Rules, EdgeWAFEmergencyAppRule{ID: r.ID, Title: r.Title, Reference: r.Reference, Mode: r.Mode, Excluded: excluded[r.ID]})
	}
	return out
}

// EdgeWAFEmergencyRuleLabel is how events and reviews name an emergency rule.
func EdgeWAFEmergencyRuleLabel(id string) string { return "Gregale emergency rule " + id }

// EdgeWAFEmergencyCategory is a WAF review group's category for a Gregale
// emergency rule's matches, whose SecLang id falls in no CRS rule file.
const EdgeWAFEmergencyCategory = "emergency"

// CodeEdgeWAFEmergencyExclusionLimit: the app already excludes
// EdgeWAFEmergencyRulesMax WAF emergency rules.
const CodeEdgeWAFEmergencyExclusionLimit = "edge_waf_emergency_exclusion_limit"

// ErrEdgeWAFEmergencyExclusionLimit is the refusal of an exclusion past the
// per-app limit.
func ErrEdgeWAFEmergencyExclusionLimit(observed int) *Problem {
	return NewProblem(http.StatusConflict, CodeEdgeWAFEmergencyExclusionLimit, "WAF emergency rule exclusion limit reached",
		fmt.Sprintf("an app can exclude at most %d WAF emergency rules; this app excludes %d. Include one again first.", EdgeWAFEmergencyRulesMax, observed)).
		WithLimit(int64(EdgeWAFEmergencyRulesMax), int64(observed)).
		WithDocs(docsBase + "/security#gregale-emergency-rules")
}

// GetEdgeWAFEmergency returns the WAF emergency rules that check an app's
// requests, their matches over window (1h, 24h or 7d; "" is 24h) and the
// rules the app excludes.
func (c *Client) GetEdgeWAFEmergency(ctx context.Context, slug, window string) (EdgeWAFEmergencyAppResponse, error) {
	var out EdgeWAFEmergencyAppResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/edge-rules/waf-emergency"
	if window != "" {
		path += "?window=" + url.QueryEscape(window)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// SetEdgeWAFEmergencyExclusion excludes (exclude=true) or includes again one
// emergency rule for an app.
func (c *Client) SetEdgeWAFEmergencyExclusion(ctx context.Context, slug, rule string, exclude bool) (EdgeWAFEmergencyAppResponse, error) {
	method := "PUT"
	if !exclude {
		method = "DELETE"
	}
	var out EdgeWAFEmergencyAppResponse
	return out, c.do(ctx, method, "/v1/apps/"+url.PathEscape(slug)+"/edge-rules/waf-emergency/"+url.PathEscape(rule)+"/exclusion", nil, &out)
}
