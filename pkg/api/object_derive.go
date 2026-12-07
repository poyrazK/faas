package api

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// ObjectStorageDeriveCapability releases derive rules on public buckets to
// an account (ADR-20261207225454).
const ObjectStorageDeriveCapability = "object-storage-derive"

// Who set a derive rule: a deploy replaces only the rules its manifest set,
// the API only the rules set by hand.
const (
	ObjectDeriveManagedByAPI      = "api"
	ObjectDeriveManagedByManifest = "manifest"
)

// Headers the public edge sets on a render request it sends to the app.
const (
	ObjectDeriveRuleHeader   = "X-Gregale-Derive-Rule"
	ObjectDeriveBucketHeader = "X-Gregale-Derive-Bucket"
	ObjectDeriveKeyHeader    = "X-Gregale-Derive-Key"
	ObjectDeriveSourceHeader = "X-Gregale-Derive-Source"
	// ObjectDeriveOutcomeHeader tells the viewer that the edge rendered the
	// object it serves: "rendered", or "rendered-unstored" when it could not
	// keep it.
	ObjectDeriveOutcomeHeader = "X-Gregale-Derive"
)

// ObjectDeriveRule renders a missing object of a public bucket through the
// app: a key the pattern matches is asked of the route once and then kept
// in the bucket.
type ObjectDeriveRule struct {
	Name    string `json:"name" yaml:"name"`
	Pattern string `json:"pattern" yaml:"pattern"`
	Route   string `json:"route" yaml:"route"`
	// Source names the object the rule renders from, with the pattern's
	// placeholders, e.g. "{key}". Empty renders without a source check.
	Source string `json:"source,omitempty" yaml:"source,omitempty"`
	// Values limits placeholders to the listed values.
	Values   map[string][]string `json:"values,omitempty" yaml:"values,omitempty"`
	MaxBytes int64               `json:"max_bytes,omitempty" yaml:"max_bytes,omitempty"`
	// Enabled defaults to true.
	Enabled *bool `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	// ManagedBy is set by the server; a manifest cannot choose it.
	ManagedBy string `json:"managed_by,omitempty" yaml:"-"`
}

// IsEnabled reports the rule's effective enabled state.
func (r ObjectDeriveRule) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// EffectiveMaxBytes is MaxBytes or the default.
func (r ObjectDeriveRule) EffectiveMaxBytes() int64 {
	if r.MaxBytes <= 0 {
		return ObjectDeriveDefaultMaxBytes
	}
	return r.MaxBytes
}

// ObjectDeriveRulesRequest replaces the rules one owner set on a bucket.
type ObjectDeriveRulesRequest struct {
	Rules []ObjectDeriveRule `json:"rules"`
	// ManagedBy is "api" (default) or "manifest".
	ManagedBy string `json:"managed_by,omitempty"`
}

// ObjectDeriveRules is a bucket's derive rules.
type ObjectDeriveRules struct {
	BucketID string             `json:"bucket_id"`
	Rules    []ObjectDeriveRule `json:"rules"`
}

// ObjectDerivePurgeRequest deletes objects a rule rendered.
type ObjectDerivePurgeRequest struct {
	// Source, when set, deletes only objects rendered from this source key.
	Source string `json:"source,omitempty"`
	// DryRun lists the keys without deleting them.
	DryRun bool `json:"dry_run,omitempty"`
}

// ObjectDerivePurgeResult lists what a purge deleted (or would delete).
type ObjectDerivePurgeResult struct {
	Rule    string   `json:"rule"`
	Keys    []string `json:"keys"`
	Deleted int      `json:"deleted"`
	DryRun  bool     `json:"dry_run,omitempty"`
	// Truncated reports that more keys remain; run the purge again.
	Truncated bool `json:"truncated,omitempty"`
}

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
	if pattern == "" || len(pattern) > 512 || !utf8.ValidString(pattern) {
		return nil, fmt.Errorf("pattern must be 1 to 512 bytes of UTF-8")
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

// ExpandObjectDeriveTemplate fills template's placeholders from values.
func ExpandObjectDeriveTemplate(template string, values map[string]string) (string, error) {
	var missing string
	out := objectDerivePlaceholderRE.ReplaceAllStringFunc(template, func(token string) string {
		name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(token, "{"), "}"), "...")
		value, ok := values[name]
		if !ok && missing == "" {
			missing = name
		}
		return value
	})
	if missing != "" {
		return "", fmt.Errorf("source uses {%s}, which the pattern does not have", missing)
	}
	return out, nil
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
	if len(r.Route) > 512 || !objectDeriveRouteRE.MatchString(r.Route) || strings.Contains(r.Route, "//") {
		return nil, fmt.Errorf("rule %s: route must be an app path such as /_derive/thumb, without a query", r.Name)
	}
	for _, segment := range strings.Split(strings.TrimPrefix(r.Route, "/"), "/") {
		if segment == "." || segment == ".." {
			return nil, fmt.Errorf("rule %s: route must not contain . or .. segments", r.Name)
		}
	}
	if r.Source != "" {
		if len(r.Source) > 512 || strings.HasPrefix(r.Source, "/") {
			return nil, fmt.Errorf("rule %s: source must be an object key template up to 512 bytes", r.Name)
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
		if len(allowed) == 0 || len(allowed) > 64 {
			return nil, fmt.Errorf("rule %s: values for {%s} must list 1 to 64 values", r.Name, name)
		}
		for _, v := range allowed {
			if v == "" || len(v) > 128 || strings.Contains(v, "/") {
				return nil, fmt.Errorf("rule %s: value %q for {%s} must be 1 to 128 bytes without /", r.Name, v, name)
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
