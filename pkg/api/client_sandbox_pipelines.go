package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Reuse is an explicit assertion that this stage is deterministic and
// safe to share across runs of the same application.
type SandboxPipelineReuse struct {
	Enabled bool   `json:"enabled" yaml:"enabled" toml:"enabled"`
	TTL     string `json:"ttl,omitempty" yaml:"ttl,omitempty" toml:"ttl,omitempty"`
}

func (p *SandboxPipelineReuse) UnmarshalJSON(data []byte) error {
	type plain SandboxPipelineReuse
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(p))
}

func (p *SandboxPipelineReuse) Seconds() (int, error) {
	if p == nil || !p.Enabled {
		if p != nil && p.TTL != "" {
			return 0, fmt.Errorf("reuse.ttl requires reuse.enabled")
		}
		return 0, nil
	}
	if p.TTL == "" {
		return int(SandboxPipelineReuseDefaultTTL / time.Second), nil
	}
	d, err := time.ParseDuration(p.TTL)
	if err != nil || d < time.Second || d > SandboxPipelineReuseMaxTTL || d%time.Second != 0 {
		return 0, fmt.Errorf("reuse.ttl must be a whole number of seconds between 1s and %s", SandboxPipelineReuseMaxTTL)
	}
	return int(d / time.Second), nil
}

const (
	SandboxPipelineExecuted = "executed"
	SandboxPipelineJoined   = "joined"
	SandboxPipelineReused   = "reused"
)

type SandboxPipelineReceipt struct {
	ID          string `json:"id"`
	Mode        string `json:"mode"`
	SourceJobID string `json:"source_job_id"`
}

// SandboxChanges applies to one sandbox step and its dependent chain.
type SandboxChanges struct {
	Include []string `json:"include,omitempty" yaml:"include,omitempty" toml:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty" yaml:"exclude,omitempty" toml:"exclude,omitempty"`
}

func (c *SandboxChanges) UnmarshalJSON(data []byte) error {
	type plain SandboxChanges
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(c))
}

func (c SandboxChanges) validate() error {
	if len(c.Include)+len(c.Exclude) == 0 {
		return fmt.Errorf("changes requires include or exclude patterns")
	}
	for _, list := range [][]string{c.Include, c.Exclude} {
		if len(list) > CIAutomationMaxPathFilters {
			return fmt.Errorf("changes allows up to %d patterns per list", CIAutomationMaxPathFilters)
		}
		seen := map[string]bool{}
		for _, pattern := range list {
			if seen[pattern] || !ValidCIPath(pattern, true) {
				return fmt.Errorf("invalid or duplicate changes pattern %q", pattern)
			}
			seen[pattern] = true
		}
	}
	return nil
}

// ValidCIPath is the common path grammar for CI and sandbox filters.
func ValidCIPath(value string, pattern bool) bool {
	limit := CIAutomationChangedPathMaxBytes
	if pattern {
		limit = CIAutomationPathPatternMaxBytes
	}
	if value == "" || len(value) > limit || !utf8.ValidString(value) || strings.ContainsRune(value, '\\') {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return false
		}
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		if pattern && (strings.ContainsAny(part, "[]{}!") || strings.Contains(part, "**") && part != "**") {
			return false
		}
	}
	return true
}

type SandboxPipelineCheckRequest struct {
	AppID    string       `json:"app_id"`
	Workflow WorkflowSpec `json:"workflow"`
}

// Supersession applies only to runs admitted from event delivery receipts.
type SandboxPipelineSupersession struct {
	Policy           string `json:"policy" yaml:"policy" toml:"policy"`
	Scope            string `json:"scope" yaml:"scope" toml:"scope"`
	DebounceSeconds  int    `json:"debounce_seconds,omitempty" yaml:"debounce_seconds,omitempty" toml:"debounce_seconds,omitempty"`
	CancelInProgress bool   `json:"cancel_in_progress,omitempty" yaml:"cancel_in_progress,omitempty" toml:"cancel_in_progress,omitempty"`
}

func (p *SandboxPipelineSupersession) UnmarshalJSON(data []byte) error {
	type plain SandboxPipelineSupersession
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(p))
}

// Diagnostic contains bounded evidence only. Never echo guest log text.
type SandboxJobDiagnostic struct {
	Category       string             `json:"category"`
	Confidence     string             `json:"confidence"`
	Evidence       SandboxJobEvidence `json:"evidence"`
	Recommendation string             `json:"recommendation"`
	RetryEligible  bool               `json:"retry_eligible"`
}

type SandboxJobEvidence struct {
	Code        string `json:"code,omitempty"`
	Phase       string `json:"phase,omitempty"`
	Signal      int    `json:"signal,omitempty"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	AllocatedMB int    `json:"allocated_mb,omitempty"`
	PeakMB      int64  `json:"peak_mb,omitempty"`
}

type SandboxPipelineCheck struct {
	UsagePolicy         *SandboxPipelineUsagePolicy     `json:"usage_policy,omitempty"`
	DailyUsage          *SandboxPipelineDailyUsage      `json:"daily_usage,omitempty"`
	UsageViolations     []SandboxPipelineUsageViolation `json:"usage_violations,omitempty"`
	RegressionGate      *SandboxPipelineRegressionGate  `json:"regression_gate,omitempty"`
	Capacity            *SandboxPipelineCapacity        `json:"capacity,omitempty"`
	Supersession        *SandboxPipelineSupersession    `json:"supersession,omitempty"`
	Budget              *SandboxPipelineBudget          `json:"budget,omitempty"`
	MaxComputeMBSeconds int64                           `json:"max_compute_mb_seconds"`
	MaxArtifactBytes    int64                           `json:"max_artifact_bytes"`
	Stages              []SandboxPipelineStage          `json:"stages"`
	PeakRAMMB           int                             `json:"peak_ram_mb"`
	MaxCommandSeconds   int                             `json:"max_command_seconds"`
	MaxWaitSeconds      int                             `json:"max_wait_seconds"`
	MaxStorageBytes     int64                           `json:"max_storage_bytes"`
	StorageQuotaBytes   int64                           `json:"storage_quota_bytes"`
}

type SandboxPipelineStage struct {
	InfrastructureRetries int                     `json:"infrastructure_retries,omitempty"`
	ReuseTTLSeconds       int                     `json:"reuse_ttl_seconds,omitempty"`
	Name                  string                  `json:"name"`
	Definition            SandboxJobDefinitionRef `json:"definition"`
	Repository            string                  `json:"repository,omitempty"`
	Ref                   string                  `json:"ref,omitempty"`
	CommitSHA             string                  `json:"commit_sha,omitempty"`
	SnapshotID            string                  `json:"snapshot_id,omitempty"`
	Artifact              string                  `json:"artifact,omitempty"`
	PreviousOutputs       bool                    `json:"previous_outputs,omitempty"`
	TemplateBuildID       string                  `json:"template_build_id,omitempty"`
	RAMMB                 int                     `json:"ram_mb"`
	TimeoutSeconds        int                     `json:"timeout_seconds"`
	MaxArtifactBytes      int64                   `json:"max_artifact_bytes"`
	MaxStorageBytes       int64                   `json:"max_storage_bytes"`
	Decision              SandboxPipelineDecision `json:"decision"`
}

type SandboxPipelineDecision struct {
	Skip      bool   `json:"skip"`
	Reason    string `json:"reason"`
	BaseSHA   string `json:"base_sha,omitempty"`
	HeadSHA   string `json:"head_sha,omitempty"`
	FileCount int    `json:"file_count,omitempty"`
}

func (c *Client) CheckSandboxPipeline(ctx context.Context, req SandboxPipelineCheckRequest) (SandboxPipelineCheck, error) {
	var out SandboxPipelineCheck
	err := c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, c.sandboxJobAdmissionHTTP(true), http.MethodPost, "/v1/sandbox-pipelines/check", req, &out, "", nil, false)
	return out, err
}
