package api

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
	// After resumes a purge past this key: a previous result's Next.
	After string `json:"after,omitempty"`
}

// ObjectDerivePurgeResult lists what one purge call deleted (or would
// delete), at most MaxObjectDerivePurgeKeys keys in key order.
type ObjectDerivePurgeResult struct {
	Rule    string   `json:"rule"`
	Keys    []string `json:"keys"`
	Deleted int      `json:"deleted"`
	// Skipped counts keys whose object changed since the render stored it
	// (the customer wrote their own object there): they are kept.
	Skipped int  `json:"skipped"`
	DryRun  bool `json:"dry_run,omitempty"`
	// Truncated reports that more keys remain: call again with After set
	// to Next.
	Truncated bool   `json:"truncated,omitempty"`
	Next      string `json:"next,omitempty"`
}
