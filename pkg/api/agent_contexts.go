package api

import "time"

// Agent context packages (ADR-20261218233807 §1–§2). The wire types of
// /v1/agent-contexts. pkg/agentcontext aliases the leaf types, so the
// archive rules and the API share one shape.

// AgentContextManifest is a package's context.yaml.
type AgentContextManifest struct {
	Name         string   `yaml:"name" json:"name"`
	Description  string   `yaml:"description,omitempty" json:"description,omitempty"`
	Requires     []string `yaml:"requires,omitempty" json:"requires,omitempty"`
	Pinned       []string `yaml:"pinned,omitempty" json:"pinned,omitempty"`
	Overrides    []string `yaml:"overrides,omitempty" json:"overrides,omitempty"`
	BudgetTokens int      `yaml:"budget_tokens,omitempty" json:"budget_tokens,omitempty"`
}

// AgentContextFile is one file of a package version, without its bytes.
// Tokens is an estimate at four bytes per token.
type AgentContextFile struct {
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	Size        int    `json:"size"`
	Tokens      int    `json:"tokens"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// AgentContextPackageRef names one exact package version.
type AgentContextPackageRef struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

// AgentContextResolvedFile is one file of a resolution and the package
// version that supplies it. Pinned files are what injection renders.
type AgentContextResolvedFile struct {
	AgentContextFile
	Package string `json:"package"`
	Version int    `json:"version"`
	Pinned  bool   `json:"pinned,omitempty"`
}

// AgentContextPackage is a package and its version pointers.
type AgentContextPackage struct {
	Name                string    `json:"name"`
	Description         string    `json:"description,omitempty"`
	LiveVersion         *int      `json:"live_version,omitempty"`
	PreviousLiveVersion *int      `json:"previous_live_version,omitempty"`
	LatestVersion       int       `json:"latest_version"`
	Versions            int       `json:"versions"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// AgentContextVersion is one immutable package version. Files is empty in
// version lists.
type AgentContextVersion struct {
	Package      string               `json:"package"`
	Version      int                  `json:"version"`
	Digest       string               `json:"digest"`
	Live         bool                 `json:"live"`
	PreviousLive bool                 `json:"previous_live,omitempty"`
	Manifest     AgentContextManifest `json:"manifest"`
	FileCount    int                  `json:"file_count"`
	TotalBytes   int64                `json:"total_bytes"`
	TotalTokens  int                  `json:"total_tokens"`
	Note         string               `json:"note,omitempty"`
	Warnings     []string             `json:"warnings,omitempty"`
	Files        []AgentContextFile   `json:"files,omitempty"`
	CreatedAt    time.Time            `json:"created_at"`
}

// AgentContextPushResult answers a push. Created is false when the push was
// identical to the latest version, which is returned unchanged.
type AgentContextPushResult struct {
	Created bool                `json:"created"`
	Version AgentContextVersion `json:"version"`
}

// AgentContextLiveRequest makes a version live.
type AgentContextLiveRequest struct {
	Version int `json:"version"`
}

// AgentContextList answers GET /v1/agent-contexts.
type AgentContextList struct {
	Packages []AgentContextPackage `json:"packages"`
}

// AgentContextVersionList answers GET /v1/agent-contexts/{name}/versions.
type AgentContextVersionList struct {
	Versions []AgentContextVersion `json:"versions"`
}

// AgentContextDiff compares two versions of one package by file path and
// hash.
type AgentContextDiff struct {
	Package         string   `json:"package"`
	From            int      `json:"from"`
	To              int      `json:"to"`
	Added           []string `json:"added"`
	Removed         []string `json:"removed"`
	Changed         []string `json:"changed"`
	ManifestChanged bool     `json:"manifest_changed"`
}

// AgentContextResolution is a package and its dependencies pinned to exact
// versions, with the merged files. ID is stable for the same inputs.
type AgentContextResolution struct {
	ID           string                     `json:"id"`
	Digest       string                     `json:"digest"`
	Root         AgentContextPackageRef     `json:"root"`
	Packages     []AgentContextPackageRef   `json:"packages"`
	Files        []AgentContextResolvedFile `json:"files"`
	TotalTokens  int                        `json:"total_tokens"`
	PinnedTokens int                        `json:"pinned_tokens"`
	BudgetTokens int                        `json:"budget_tokens,omitempty"`
	CreatedAt    time.Time                  `json:"created_at"`
}

// AgentContextIndex answers GET …/index: the resolution's files and the
// rendered INDEX.md.
type AgentContextIndex struct {
	Resolution AgentContextResolution `json:"resolution"`
	Markdown   string                 `json:"markdown"`
}

// AgentContextSearchRequest is a keyword search over a resolution's files.
type AgentContextSearchRequest struct {
	Query string `json:"query"`
	Limit int    `json:"limit,omitempty"`
}

// AgentContextSearchHit is one matching line.
type AgentContextSearchHit struct {
	Path         string `json:"path"`
	Line         int    `json:"line"`
	Text         string `json:"text"`
	MatchedTerms int    `json:"matched_terms"`
}

// AgentContextSearchResult answers a search.
type AgentContextSearchResult struct {
	ResolutionID string                  `json:"resolution_id"`
	Hits         []AgentContextSearchHit `json:"hits"`
	// Truncated means the resolution's files exceed the search byte bound
	// and some were not searched.
	Truncated bool `json:"truncated,omitempty"`
}
