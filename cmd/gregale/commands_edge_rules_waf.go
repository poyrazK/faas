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
// "") clears that list. The merge works on the stored JSON, so a field a
// newer apid stores and this CLI does not know is kept as stored.
func mergeEdgeRuleWAFAction(stored json.RawMessage, in edgeRuleActionInputs, visited map[string]bool) (json.RawMessage, error) {
	doc := map[string]json.RawMessage{}
	if len(stored) > 0 && string(stored) != "null" {
		if err := json.Unmarshal(stored, &doc); err != nil {
			return nil, fmt.Errorf("read the rule's stored waf action: %w", err)
		}
	}
	given, err := edgeRuleWAFActionFromInputs(in)
	if err != nil {
		return nil, err
	}
	givenDoc, err := jsonObject(given)
	if err != nil {
		return nil, err
	}
	setKnownKeys(doc, givenDoc, func(flagName string) bool { return visited[flagName] })
	// Validate (and normalize) the settings this CLI knows.
	mergedJSON, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var a api.EdgeRuleWAFAction
	if err := json.Unmarshal(mergedJSON, &a); err != nil {
		return nil, fmt.Errorf("read the merged waf action: %w", err)
	}
	if a.Mode != "" && a.Mode != "observe" && a.ParanoiaLevel > 1 && !visited["waf-paranoia-level"] {
		return nil, fmt.Errorf("the rule is at paranoia level %d and %s checks requests in-path at level 1 only; add --waf-paranoia-level 1", a.ParanoiaLevel, a.Mode)
	}
	if err := a.Validate(); err != nil {
		return nil, errToError(err)
	}
	normalized, err := jsonObject(a)
	if err != nil {
		return nil, err
	}
	setKnownKeys(doc, normalized, func(string) bool { return true })
	return json.Marshal(doc)
}

// edgeRuleWAFFlagKeys maps each kind=waf update flag to the action key it
// sets.
var edgeRuleWAFFlagKeys = map[string]string{
	"waf-mode":               "mode",
	"waf-paranoia-level":     "paranoia_level",
	"waf-anomaly-threshold":  "anomaly_threshold",
	"waf-inspect-body-bytes": "inspect_body_bytes",
	"waf-exclude-rules":      "exclude_rule_ids",
	"waf-graphql-paths":      "graphql_paths",
}

// setKnownKeys copies each WAF key whose flag passes from src into doc,
// deleting it from doc when src leaves it out (an omitted zero value).
func setKnownKeys(doc, src map[string]json.RawMessage, include func(flagName string) bool) {
	for flagName, key := range edgeRuleWAFFlagKeys {
		if !include(flagName) {
			continue
		}
		if v, ok := src[key]; ok {
			doc[key] = v
		} else {
			delete(doc, key)
		}
	}
}

func jsonObject(v any) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	return out, json.Unmarshal(b, &out)
}
