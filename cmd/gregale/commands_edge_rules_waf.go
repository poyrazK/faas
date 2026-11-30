package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// edgeRuleWAFFlags are the kind=waf flags shared by `edge-rules create` and
// `edge-rules update` (ADR-831).
type edgeRuleWAFFlags struct {
	mode             *string
	paranoiaLevel    *int
	anomalyThreshold *int
	excludeRules     *string
	inspectBodyBytes *int
	graphqlPaths     *string
}

func addEdgeRuleWAFFlags(fs *flag.FlagSet) edgeRuleWAFFlags {
	return edgeRuleWAFFlags{
		mode: fs.String("waf-mode", "",
			"kind=waf: observe (default), warn, or block; warn and block check headers and URL in-path at paranoia level 1"),
		paranoiaLevel: fs.Int("waf-paranoia-level", 0,
			fmt.Sprintf("kind=waf: OWASP CRS paranoia level 1..%d (default %d)", api.MaxEdgeWAFParanoiaLevel, api.EdgeWAFDefaultParanoiaLevel)),
		anomalyThreshold: fs.Int("waf-anomaly-threshold", 0,
			fmt.Sprintf("kind=waf: anomaly score that counts as a detection, 1..%d (default %d)", api.MaxEdgeWAFAnomalyThreshold, api.EdgeWAFDefaultAnomalyThreshold)),
		excludeRules: fs.String("waf-exclude-rules", "",
			"kind=waf: comma-separated CRS rule IDs to leave out of scoring, e.g. 942100,920350"),
		inspectBodyBytes: fs.Int("waf-inspect-body-bytes", 0,
			fmt.Sprintf("kind=waf: request body bytes to inspect, 1..%d (default %d)", api.MaxEdgeWAFInspectBodyBytes, api.EdgeWAFDefaultInspectBodyBytes)),
		graphqlPaths: fs.String("waf-graphql-paths", "",
			"kind=waf: comma-separated GraphQL endpoint paths besides /graphql and /api/graphql, e.g. /query; checks there score values, not query text"),
	}
}

func buildEdgeRuleWAFAction(in edgeRuleActionInputs) (json.RawMessage, error) {
	a, err := edgeRuleWAFActionFromInputs(in)
	if err != nil {
		return nil, err
	}
	return validEdgeRuleWAFAction(a)
}

func edgeRuleWAFActionFromInputs(in edgeRuleActionInputs) (api.EdgeRuleWAFAction, error) {
	a := api.EdgeRuleWAFAction{
		Mode:             in.WAFMode,
		ParanoiaLevel:    in.WAFParanoiaLevel,
		AnomalyThreshold: in.WAFAnomalyThreshold,
		InspectBodyBytes: in.WAFInspectBodyBytes,
	}
	for _, field := range strings.Split(in.WAFExcludeRules, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		id, err := strconv.Atoi(field)
		if err != nil {
			return a, fmt.Errorf("--waf-exclude-rules: %q is not a rule ID", field)
		}
		a.ExcludeRuleIDs = append(a.ExcludeRuleIDs, id)
	}
	for _, p := range strings.Split(in.WAFGraphQLPaths, ",") {
		if p = strings.TrimSpace(p); p != "" {
			a.GraphQLPaths = append(a.GraphQLPaths, p)
		}
	}
	return a, nil
}

func validEdgeRuleWAFAction(a api.EdgeRuleWAFAction) (json.RawMessage, error) {
	if err := a.Validate(); err != nil {
		return nil, errToError(err)
	}
	return marshalAction(a)
}

// mergeEdgeRuleWAFAction applies the kind=waf flags given to `edge-rules
// update` onto the rule's stored action. A flag left out keeps the stored
// value, so `--waf-mode block` alone no longer drops the rule's excluded
// rule IDs or GraphQL paths. A list flag given empty (--waf-exclude-rules
// "") clears that list.
func mergeEdgeRuleWAFAction(stored json.RawMessage, in edgeRuleActionInputs, visited map[string]bool) (json.RawMessage, error) {
	var a api.EdgeRuleWAFAction
	if len(stored) > 0 && string(stored) != "null" {
		if err := json.Unmarshal(stored, &a); err != nil {
			return nil, fmt.Errorf("read the rule's stored waf action: %w", err)
		}
	}
	given, err := edgeRuleWAFActionFromInputs(in)
	if err != nil {
		return nil, err
	}
	if visited["waf-mode"] {
		a.Mode = given.Mode
	}
	if visited["waf-paranoia-level"] {
		a.ParanoiaLevel = given.ParanoiaLevel
	}
	if visited["waf-anomaly-threshold"] {
		a.AnomalyThreshold = given.AnomalyThreshold
	}
	if visited["waf-inspect-body-bytes"] {
		a.InspectBodyBytes = given.InspectBodyBytes
	}
	if visited["waf-exclude-rules"] {
		a.ExcludeRuleIDs = given.ExcludeRuleIDs
	}
	if visited["waf-graphql-paths"] {
		a.GraphQLPaths = given.GraphQLPaths
	}
	return validEdgeRuleWAFAction(a)
}
