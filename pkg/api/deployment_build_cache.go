package api

// DeploymentBuildCache separates reuse of a whole image from the BuildKit
// cache offered to a build. A restored cache can still miss individual steps.
type DeploymentBuildCache struct {
	Status               string `json:"status"`
	Reason               string `json:"reason"`
	DependenciesRestored *bool  `json:"dependencies_restored,omitempty"`
	PreviousDeployment   string `json:"previous_deployment,omitempty"`
}

const (
	CacheReasonExactMatch         = "exact_match"
	CacheReasonCleanRebuild       = "clean_rebuild"
	CacheReasonEntryMissing       = "entry_missing"
	CacheReasonSourceChanged      = "source_changed"
	CacheReasonRecipeChanged      = "recipe_changed"
	CacheReasonBuilderUnavailable = "builder_unavailable"
	CacheReasonCacheUnavailable   = "cache_unavailable"
	CacheReasonLeaseFailed        = "lease_failed"
	CacheReasonReuseUnavailable   = "reuse_unavailable"
	CacheReasonEntryInvalid       = "entry_invalid"
	CacheReasonSourceMapsInvalid  = "source_maps_invalid"
	CacheReasonBuilderChanged     = "builder_changed"
	CacheReasonOriginUnverified   = "origin_unverified"
)
