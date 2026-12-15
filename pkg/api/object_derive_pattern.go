package api

// Derive rule patterns and rule selection (ADR-20261207225454). Not DTOs:
// the edge, apid and the CLI share them to check rules the same way.

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	objectDeriveRuleNameRE    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	objectDerivePlaceholderRE = regexp.MustCompile(`\{([^{}]*)\}`)
	objectDeriveParamNameRE   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	objectDeriveRouteRE       = regexp.MustCompile(`^/[A-Za-z0-9._~/-]*$`)
)

// reservedObjectDeriveParams are query names the edge sets itself.
var reservedObjectDeriveParams = []string{"source"}

// ObjectDerivePattern is a compiled derive rule pattern.
type ObjectDerivePattern struct {
	re *regexp.Regexp
	// names in capture order.
	names []string
	// literalPrefix is the pattern's text before its first placeholder.
	literalPrefix string
}

// CompileObjectDerivePattern parses a pattern: an object key in which
// {name} matches one or more characters other than "/" and {name...}
// matches the rest of the key, at most once.
func CompileObjectDerivePattern(pattern string) (*ObjectDerivePattern, error) {
	if pattern == "" || len(pattern) > MaxObjectDeriveTemplateBytes || !utf8.ValidString(pattern) {
		return nil, fmt.Errorf("pattern must be 1 to %d bytes of UTF-8", MaxObjectDeriveTemplateBytes)
	}
	if strings.HasPrefix(pattern, "/") {
		return nil, fmt.Errorf("pattern is an object key and must not start with /")
	}
	for _, r := range pattern {
		if r < 0x20 || r == 0x7f || r == '\\' || r == '?' || r == '#' {
			return nil, fmt.Errorf("pattern contains a character object keys on a public bucket cannot hold")
		}
	}
	var b strings.Builder
	b.WriteString("^")
	p := &ObjectDerivePattern{}
	rest := false
	last := 0
	for _, loc := range objectDerivePlaceholderRE.FindAllStringSubmatchIndex(pattern, -1) {
		literal := pattern[last:loc[0]]
		if strings.ContainsAny(literal, "{}") {
			return nil, fmt.Errorf("pattern has an unbalanced { or }")
		}
		if len(p.names) == 0 {
			p.literalPrefix = literal
		}
		b.WriteString(regexp.QuoteMeta(literal))
		name := pattern[loc[2]:loc[3]]
		greedy := strings.HasSuffix(name, "...")
		name = strings.TrimSuffix(name, "...")
		if !objectDeriveParamNameRE.MatchString(name) {
			return nil, fmt.Errorf("placeholder {%s} must be a lower-case name such as {width} or {key...}", name)
		}
		if slices.Contains(p.names, name) {
			return nil, fmt.Errorf("placeholder {%s} appears twice", name)
		}
		if greedy {
			if rest {
				return nil, fmt.Errorf("only one {name...} placeholder may appear")
			}
			rest = true
			b.WriteString(`(.+)`)
		} else {
			b.WriteString(`([^/]+)`)
		}
		p.names = append(p.names, name)
		last = loc[1]
	}
	tail := pattern[last:]
	if strings.ContainsAny(tail, "{}") {
		return nil, fmt.Errorf("pattern has an unbalanced { or }")
	}
	if len(p.names) == 0 {
		return nil, fmt.Errorf("pattern needs at least one placeholder such as {key...}")
	}
	if rest && strings.Contains(tail, "/") {
		return nil, fmt.Errorf("text after {name...} must not contain /")
	}
	b.WriteString(regexp.QuoteMeta(tail))
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("pattern: %w", err)
	}
	p.re = re
	return p, nil
}

// Names lists the pattern's placeholders in order.
func (p *ObjectDerivePattern) Names() []string { return slices.Clone(p.names) }

// LiteralPrefix is the pattern's text before its first placeholder.
func (p *ObjectDerivePattern) LiteralPrefix() string { return p.literalPrefix }

// Match returns the placeholder values for key, or false.
func (p *ObjectDerivePattern) Match(key string) (map[string]string, bool) {
	m := p.re.FindStringSubmatch(key)
	if m == nil {
		return nil, false
	}
	out := make(map[string]string, len(p.names))
	for i, name := range p.names {
		value := m[i+1]
		if value == "." || value == ".." || strings.Contains(value, "//") || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
			return nil, false
		}
		for _, segment := range strings.Split(value, "/") {
			if segment == "." || segment == ".." {
				return nil, false
			}
		}
		out[name] = value
	}
	return out, true
}

// ExpandObjectDeriveTemplate fills template's placeholders from values. A
// placeholder must name one of them, and braces must pair.
func ExpandObjectDeriveTemplate(template string, values map[string]string) (string, error) {
	var b strings.Builder
	last := 0
	for _, loc := range objectDerivePlaceholderRE.FindAllStringSubmatchIndex(template, -1) {
		literal := template[last:loc[0]]
		if strings.ContainsAny(literal, "{}") {
			return "", fmt.Errorf("source has an unbalanced { or }")
		}
		b.WriteString(literal)
		name := strings.TrimSuffix(template[loc[2]:loc[3]], "...")
		value, ok := values[name]
		if !ok || !objectDeriveParamNameRE.MatchString(name) {
			return "", fmt.Errorf("source uses {%s}, which the pattern does not have", name)
		}
		b.WriteString(value)
		last = loc[1]
	}
	if strings.ContainsAny(template[last:], "{}") {
		return "", fmt.Errorf("source has an unbalanced { or }")
	}
	b.WriteString(template[last:])
	return b.String(), nil
}

// ObjectDeriveQuery is the query string of a render request: the pattern's
// placeholders and, when the rule has one, the source key. The key being
// rendered travels in ObjectDeriveKeyHeader.
func ObjectDeriveQuery(values map[string]string, source string) string {
	q := url.Values{}
	for name, value := range values {
		q.Set(name, value)
	}
	if source != "" {
		q.Set("source", source)
	}
	return q.Encode()
}

// ValidateObjectDeriveRule checks one rule and returns its compiled pattern.
func ValidateObjectDeriveRule(r ObjectDeriveRule) (*ObjectDerivePattern, error) {
	if !objectDeriveRuleNameRE.MatchString(r.Name) {
		return nil, fmt.Errorf("rule name %q must match ^[a-z][a-z0-9-]{0,62}$", r.Name)
	}
	p, err := CompileObjectDerivePattern(r.Pattern)
	if err != nil {
		return nil, fmt.Errorf("rule %s: %w", r.Name, err)
	}
	for _, name := range p.names {
		if slices.Contains(reservedObjectDeriveParams, name) {
			return nil, fmt.Errorf("rule %s: placeholder {%s} is reserved; the edge sends it itself", r.Name, name)
		}
	}
	if len(r.Route) > MaxObjectDeriveTemplateBytes || !objectDeriveRouteRE.MatchString(r.Route) || strings.Contains(r.Route, "//") {
		return nil, fmt.Errorf("rule %s: route must be an app path such as /_derive/thumb, without a query", r.Name)
	}
	for _, segment := range strings.Split(strings.TrimPrefix(r.Route, "/"), "/") {
		if segment == "." || segment == ".." {
			return nil, fmt.Errorf("rule %s: route must not contain . or .. segments", r.Name)
		}
	}
	if ObjectDeriveRouteReserved(r.Route) {
		return nil, fmt.Errorf("rule %s: route %s is a platform path, not an app route", r.Name, r.Route)
	}
	if r.Source != "" {
		if len(r.Source) > MaxObjectDeriveTemplateBytes || strings.HasPrefix(r.Source, "/") {
			return nil, fmt.Errorf("rule %s: source must be an object key template up to %d bytes", r.Name, MaxObjectDeriveTemplateBytes)
		}
		values := make(map[string]string, len(p.names))
		for _, name := range p.names {
			values[name] = "x"
		}
		if _, err := ExpandObjectDeriveTemplate(r.Source, values); err != nil {
			return nil, fmt.Errorf("rule %s: %w", r.Name, err)
		}
		if r.Source == r.Pattern {
			return nil, fmt.Errorf("rule %s: source must differ from pattern, or a render would replace its own source", r.Name)
		}
	}
	for name, allowed := range r.Values {
		if !slices.Contains(p.names, name) {
			return nil, fmt.Errorf("rule %s: values names {%s}, which the pattern does not have", r.Name, name)
		}
		if len(allowed) == 0 || len(allowed) > MaxObjectDeriveAllowedValues {
			return nil, fmt.Errorf("rule %s: values for {%s} must list 1 to %d values", r.Name, name, MaxObjectDeriveAllowedValues)
		}
		for _, v := range allowed {
			if v == "" || len(v) > MaxObjectDeriveValueBytes || strings.Contains(v, "/") {
				return nil, fmt.Errorf("rule %s: value %q for {%s} must be 1 to %d bytes without /", r.Name, v, name, MaxObjectDeriveValueBytes)
			}
		}
	}
	if r.MaxBytes < 0 || r.MaxBytes > ObjectDeriveMaxBytes {
		return nil, fmt.Errorf("rule %s: max_bytes must be at most %d", r.Name, ObjectDeriveMaxBytes)
	}
	if r.ManagedBy != "" && r.ManagedBy != ObjectDeriveManagedByAPI && r.ManagedBy != ObjectDeriveManagedByManifest {
		return nil, fmt.Errorf("rule %s: managed_by must be api or manifest", r.Name)
	}
	return p, nil
}

// ValidateObjectDeriveRules checks a whole rule set: each rule, unique
// names and patterns, and the per-bucket count.
func ValidateObjectDeriveRules(rules []ObjectDeriveRule) error {
	if len(rules) > MaxObjectDeriveRulesPerBucket {
		return fmt.Errorf("a bucket holds at most %d derive rules", MaxObjectDeriveRulesPerBucket)
	}
	names := map[string]bool{}
	patterns := map[string]string{}
	for _, r := range rules {
		if _, err := ValidateObjectDeriveRule(r); err != nil {
			return err
		}
		if names[r.Name] {
			return fmt.Errorf("rule %s appears twice", r.Name)
		}
		names[r.Name] = true
		if other, ok := patterns[r.Pattern]; ok {
			return fmt.Errorf("rules %s and %s have the same pattern", other, r.Name)
		}
		patterns[r.Pattern] = r.Name
	}
	return nil
}

// ObjectDeriveAllowed reports whether values pass the rule's allow-lists.
func ObjectDeriveAllowed(r ObjectDeriveRule, values map[string]string) bool {
	for name, allowed := range r.Values {
		if !slices.Contains(allowed, values[name]) {
			return false
		}
	}
	return true
}

// ObjectDeriveRuleSet is a bucket's enabled rules with their patterns
// compiled.
type ObjectDeriveRuleSet struct {
	rules    []ObjectDeriveRule
	patterns []*ObjectDerivePattern
}

// CompileObjectDeriveRuleSet compiles the enabled rules; a rule whose
// pattern no longer compiles is skipped.
func CompileObjectDeriveRuleSet(rules []ObjectDeriveRule) *ObjectDeriveRuleSet {
	set := &ObjectDeriveRuleSet{}
	for _, r := range rules {
		if !r.IsEnabled() {
			continue
		}
		p, err := CompileObjectDerivePattern(r.Pattern)
		if err != nil {
			continue
		}
		set.rules = append(set.rules, r)
		set.patterns = append(set.patterns, p)
	}
	return set
}

// Empty reports whether the set renders nothing.
func (s *ObjectDeriveRuleSet) Empty() bool { return s == nil || len(s.rules) == 0 }

// Select picks the rule for key: the longest literal prefix wins, then the
// lowest name.
func (s *ObjectDeriveRuleSet) Select(key string) (ObjectDeriveRule, map[string]string, bool) {
	if s == nil {
		return ObjectDeriveRule{}, nil, false
	}
	var best ObjectDeriveRule
	var bestValues map[string]string
	bestPrefix := -1
	for i, r := range s.rules {
		values, ok := s.patterns[i].Match(key)
		if !ok {
			continue
		}
		if n := len(s.patterns[i].literalPrefix); n > bestPrefix || n == bestPrefix && r.Name < best.Name {
			best, bestValues, bestPrefix = r, values, n
		}
	}
	return best, bestValues, bestPrefix >= 0
}

// ObjectDeriveDocsURL documents derive rules.
const ObjectDeriveDocsURL = docsBase + "/object-storage#derived-objects-preview"

// ErrObjectDeriveRuleLimit refuses a rules change that would leave more than
// MaxObjectDeriveRulesPerBucket rules on a bucket across both owners.
func ErrObjectDeriveRuleLimit(observed int) *Problem {
	return NewProblem(http.StatusConflict, "object_derive_rule_limit", "Too many derive rules",
		fmt.Sprintf("a bucket holds at most %d derive rules across the API and the manifest; this change would leave %d", MaxObjectDeriveRulesPerBucket, observed)).
		WithLimit(MaxObjectDeriveRulesPerBucket, int64(observed)).WithDocs(ObjectDeriveDocsURL)
}

// objectDeriveReservedRoutes are path prefixes the app path behind the edge
// serves for the platform, ahead of every app's own routes:
// gatewayd-internal's private management and metrics API and its scheduler
// synth routes. A render request must never reach them: its answer would be
// stored in a public bucket.
var objectDeriveReservedRoutes = []string{"/v1/internal", "/v1/synthesize", "/v1/invocations"}

// ObjectDeriveRouteReserved reports whether route is, or is under, a platform
// path. The comparison ignores case so no spelling slips past a
// case-insensitive router.
func ObjectDeriveRouteReserved(route string) bool {
	lower := strings.ToLower(route)
	for _, p := range objectDeriveReservedRoutes {
		if lower == p || strings.HasPrefix(lower, p+"/") || strings.HasPrefix(lower, p+":") {
			return true
		}
	}
	return false
}

// ValidObjectDeriveRuleName reports whether name is a valid rule name.
func ValidObjectDeriveRuleName(name string) bool { return objectDeriveRuleNameRE.MatchString(name) }
