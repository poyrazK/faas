package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/runfile"

	"github.com/google/uuid"
)

// ExecutionRuntime is the closed set of interpreters with a sanitized runtime
// snapshot and a guest-side one-shot executor. Compiled runtimes intentionally
// do not appear in v1: compilation belongs in the builder isolation boundary,
// not in a restored execution guest.
type ExecutionRuntime string

const (
	ExecutionRuntimeNode22    ExecutionRuntime = "node22"
	ExecutionRuntimeNode24    ExecutionRuntime = "node24"
	ExecutionRuntimePython312 ExecutionRuntime = "python312"
	ExecutionRuntimePython313 ExecutionRuntime = "python313"
)

// Valid reports whether the runtime has an initial one-shot execution
// contract. Availability of a particular snapshot is checked later by the
// scheduler; a missing snapshot must cold boot the same sanitized image.
func (r ExecutionRuntime) Valid() bool {
	switch r {
	case ExecutionRuntimeNode22, ExecutionRuntimeNode24,
		ExecutionRuntimePython312, ExecutionRuntimePython313:
		return true
	default:
		return false
	}
}

// ExecutionNetworkMode is deliberately a closed set. "none" means the guest
// receives loopback only: no tenant bridge route, service discovery, DNS, or
// public egress is installed for the disposable VM.
type ExecutionNetworkMode string

const ExecutionNetworkNone ExecutionNetworkMode = "none"

// ExecutionNetworkAllowlist lets a Run reach the domain names it lists on TCP
// 80 and 443, and nothing else (ADR-20261224160000).
const ExecutionNetworkAllowlist ExecutionNetworkMode = "allowlist"

// NormalizeExecutionNetworkAllow checks an allowlist Run's domain names and
// returns them sorted without repeats. A name matches itself and every name
// below it. No names is not an allowlist.
func NormalizeExecutionNetworkAllow(allow []string) ([]string, error) {
	if len(allow) == 0 {
		return nil, errors.New("network.allow must name at least one domain")
	}
	if len(allow) > ExecutionNetworkAllowMax {
		return nil, fmt.Errorf("network.allow holds %d domains; at most %d are allowed", len(allow), ExecutionNetworkAllowMax)
	}
	out := slices.Clone(allow)
	for _, name := range out {
		if !ValidSandboxEgressRule(name) {
			return nil, fmt.Errorf("network.allow entry %q must be a lowercase public domain name such as api.example.com", name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// ExecutionNetworkPolicy is separate from the resource limits. The zero value
// is not a policy; a request without one gets ExecutionNetworkNone.
type ExecutionNetworkPolicy struct {
	Mode ExecutionNetworkMode `json:"mode"`
	// Allow holds the domain names an allowlist Run may reach; it is empty in
	// every other mode (ADR-20261224160000).
	Allow []string `json:"allow,omitempty"`
}

// Validate checks a resolved policy: a known mode, with names in canonical
// form exactly when the mode is allowlist.
func (p ExecutionNetworkPolicy) Validate() error {
	switch p.Mode {
	case ExecutionNetworkNone:
		if len(p.Allow) != 0 {
			return errors.New("network.allow requires network.mode allowlist")
		}
		return nil
	case ExecutionNetworkAllowlist:
		allow, err := NormalizeExecutionNetworkAllow(p.Allow)
		if err == nil && !slices.Equal(allow, p.Allow) {
			err = errors.New("network.allow is not in canonical form")
		}
		return err
	}
	return fmt.Errorf("network.mode %q is not supported; use none or allowlist", p.Mode)
}

// resolveExecutionNetwork is the policy a request admits: none without one,
// and an allowlist in canonical form.
func resolveExecutionNetwork(requested *ExecutionNetworkPolicy, plan Plan) (ExecutionNetworkPolicy, *Problem) {
	network := ExecutionNetworkPolicy{Mode: ExecutionNetworkNone}
	if requested != nil {
		network = *requested
		if network.Mode == "" {
			network.Mode = ExecutionNetworkNone
		}
	}
	if network.Mode == ExecutionNetworkAllowlist {
		if !plan.ExecutionExtensionsAllowed() {
			return ExecutionNetworkPolicy{}, ErrExecutionExtensionsNotAllowed(plan)
		}
		allow, err := NormalizeExecutionNetworkAllow(network.Allow)
		if err != nil {
			return ExecutionNetworkPolicy{}, executionInvalid(CodeExecutionNetworkInvalid, err.Error())
		}
		network.Allow = allow
	}
	if err := network.Validate(); err != nil {
		return ExecutionNetworkPolicy{}, executionInvalid(CodeExecutionNetworkInvalid, err.Error())
	}
	return network, nil
}

// ExecutionLimitRequest contains caller-selectable limits. Zero means use the
// plan default; negative values are always invalid.
type ExecutionLimitRequest struct {
	Class            ExecutionClass `json:"execution_class,omitempty"`
	MaxArtifactBytes int64          `json:"max_artifact_bytes,omitempty"`
	TimeoutMS        int            `json:"timeout_ms,omitempty"`
	MemoryMB         int            `json:"memory_mb,omitempty"`
	CPUMillicores    int            `json:"cpu_millicores,omitempty"`
	EphemeralDiskMB  int            `json:"ephemeral_disk_mb,omitempty"`
	MaxOutputBytes   int            `json:"max_output_bytes,omitempty"`
}

// ExecutionFile is one regular file in an ephemeral source bundle. Content
// is base64 encoded by JSON clients and exists only for the lifetime of the
// execution; it is never persisted in the customer-facing execution receipt.
type ExecutionFile struct {
	Path    string `json:"path"`
	Content []byte `json:"content"`
}

// ExecutionArtifactInput stages one artifact visible to the authenticated
// principal into the next run's ephemeral files bundle.
type ExecutionArtifactInput struct {
	ExecutionID string `json:"execution_id,omitempty"`
	Name        string `json:"name,omitempty"`
	// GrantToken is a one-time capability for importing one artifact from a
	// different Runs key family. The raw token is never persisted in the run.
	GrantToken string `json:"grant_token,omitempty"`
	Path       string `json:"path"`
}

const ExecutionArtifactInputMaxFiles = 8

// ExecutionIntegrationMaxIDs bounds the account-scoped managed integrations
// one disposable Run may ask the control plane to expose to a future broker.
const ExecutionIntegrationMaxIDs = 25

const (
	// ExecutionBundleMaxFiles prevents a caller from turning admission into a
	// directory-tree allocation attack. The plan's source-byte limit remains
	// the authoritative total-content cap.
	ExecutionBundleMaxFiles    = 256
	ExecutionBundleMaxPathSize = 256
)

// ExecutionArtifact is an explicitly selected output file. Content is base64
// in JSON; its complete serialized metadata and content share MaxOutputBytes.
type ExecutionArtifact struct {
	FileID    string `json:"file_id,omitempty"`
	Name      string `json:"name"`
	SizeBytes int    `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Content   []byte `json:"content"`
}

// CreateExecutionRequest is the caller-authored one-shot execution contract.
// Source and input are never included in ExecutionResponse.
type CreateExecutionRequest struct {
	CustomerRef     string                   `json:"customer_ref,omitempty"`
	EnvironmentID   string                   `json:"environment_id,omitempty"`
	InputFiles      []ExecutionFileInput     `json:"input_files,omitempty"`
	ArtifactStorage ExecutionArtifactStorage `json:"artifact_storage,omitempty"`
	WorkflowID      string                   `json:"workflow_id,omitempty"`
	StepLabel       string                   `json:"step_label,omitempty"`
	// IntegrationIDs requests explicit control-plane grants for this Run. It
	// is intentionally absent from ResolvedExecutionRequest and the guest payload.
	IntegrationIDs []string                 `json:"integration_ids,omitempty"`
	Profile        ExecutionProfile         `json:"profile,omitempty"`
	Runtime        ExecutionRuntime         `json:"runtime"`
	Source         string                   `json:"source,omitempty"`
	Entrypoint     string                   `json:"entrypoint,omitempty"`
	Files          []ExecutionFile          `json:"files,omitempty"`
	ArtifactInputs []ExecutionArtifactInput `json:"artifact_inputs,omitempty"`
	OutputFiles    []string                 `json:"output_files,omitempty"`
	Input          json.RawMessage          `json:"input,omitempty"`
	InputSchema    json.RawMessage          `json:"input_schema,omitempty"`
	ResultSchema   json.RawMessage          `json:"result_schema,omitempty"`
	Limits         *ExecutionLimitRequest   `json:"limits,omitempty"`
	Network        *ExecutionNetworkPolicy  `json:"network,omitempty"`
}

// ResolvedExecutionLimits is the immutable envelope admitted by apid and
// enforced independently by the scheduler, VMM cgroup, and guest executor.
type ResolvedExecutionLimits struct {
	Class            ExecutionClass `json:"execution_class,omitempty"`
	MaxArtifactBytes int64          `json:"max_artifact_bytes,omitempty"`
	TimeoutMS        int            `json:"timeout_ms"`
	MemoryMB         int            `json:"memory_mb"`
	CPUMillicores    int            `json:"cpu_millicores"`
	EphemeralDiskMB  int            `json:"ephemeral_disk_mb"`
	MaxOutputBytes   int            `json:"max_output_bytes"`
	PIDsMax          int            `json:"pids_max"`
}

// ResolvedExecutionRequest is the normalized form persisted as execution
// intent. Input is always valid JSON and Network.Mode is always explicit.
type ResolvedExecutionRequest struct {
	EnvironmentID   string
	StoredInputs    []runfile.Ref
	StoredOutputs   []runfile.Ref
	ArtifactStorage ExecutionArtifactStorage
	Profile         ExecutionProfile
	Runtime         ExecutionRuntime
	Source          string
	Entrypoint      string
	Files           []ExecutionFile
	OutputFiles     []string
	Input           json.RawMessage
	ResultSchema    json.RawMessage
	Limits          ResolvedExecutionLimits
	Network         ExecutionNetworkPolicy
}

// SourceBytes returns the admitted source footprint for state accounting. It
// counts file content for bundles and the legacy source string otherwise.
func (r ResolvedExecutionRequest) SourceBytes() int {
	if len(r.Files) == 0 {
		return len(r.Source)
	}
	total := 0
	for _, file := range r.Files {
		total += len(file.Content)
	}
	return total
}

// ExecutionSnapshotShape identifies the caller-controlled portion of a
// compatible runtime snapshot. Kernel, guest-executor, architecture, and base
// image digests are added by the snapshot catalog.
type ExecutionSnapshotShape struct {
	Profile         ExecutionProfile `json:"profile,omitempty"`
	Runtime         ExecutionRuntime `json:"runtime"`
	MemoryMB        int              `json:"memory_mb"`
	EphemeralDiskMB int              `json:"ephemeral_disk_mb"`
	// Networked is whether the machine has a network device, as an allowlist
	// Run's does (ADR-20261224160000 amendment 1). Operators configure these
	// shapes separately, so it is not part of the shape's JSON.
	Networked bool `json:"-"`
}

// SnapshotShape returns the fields that must not be silently changed between
// snapshot capture and restore. CPU is absent because it is enforced as a host
// cgroup quota rather than a Firecracker machine shape.
func (r ResolvedExecutionRequest) SnapshotShape() ExecutionSnapshotShape {
	profile := r.Profile
	if profile.Normalized() == ExecutionProfileStandard {
		profile = ""
	}
	return ExecutionSnapshotShape{
		Profile:         profile,
		Runtime:         r.Runtime,
		MemoryMB:        r.Limits.MemoryMB,
		EphemeralDiskMB: r.Limits.EphemeralDiskMB,
		Networked:       r.Network.Mode == ExecutionNetworkAllowlist,
	}
}

// NormalizeExecutionIntegrationIDs validates a request's control-plane-only
// integration allowlist and returns a canonical sorted copy. IDs are never
// copied into ResolvedExecutionRequest, which is sealed for the guest.
func NormalizeExecutionIntegrationIDs(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > ExecutionIntegrationMaxIDs {
		return nil, fmt.Errorf("integration_ids may contain at most %d IDs", ExecutionIntegrationMaxIDs)
	}
	normalized := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, value := range ids {
		if len(value) != 36 {
			return nil, fmt.Errorf("integration_ids must contain UUIDs")
		}
		id, err := uuid.Parse(value)
		if err != nil {
			return nil, fmt.Errorf("integration_ids must contain UUIDs")
		}
		canonical := id.String()
		if _, duplicate := seen[canonical]; duplicate {
			return nil, fmt.Errorf("integration_ids must not contain duplicates")
		}
		seen[canonical] = struct{}{}
		normalized = append(normalized, canonical)
	}
	sort.Strings(normalized)
	return normalized, nil
}

// Resolve validates a caller request against the selected plan and fills every
// default. No persistence, scheduling, or VM work may occur before this gate.
func (r CreateExecutionRequest) Resolve(plan Plan) (ResolvedExecutionRequest, *Problem) {
	for _, schema := range []json.RawMessage{r.InputSchema, r.ResultSchema} {
		if len(schema) > ExecutionContractSchemaMaxBytes || len(schema) > 0 && !json.Valid(schema) {
			return ResolvedExecutionRequest{}, executionInvalid("execution_contract_invalid", "schemas must be valid JSON and at most 64 KiB each")
		}
	}
	if _, err := NormalizeExecutionIntegrationIDs(r.IntegrationIDs); err != nil {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, err.Error())
	}
	if err := ValidateExecutionWorkflowMetadata(r.WorkflowID, r.StepLabel); err != nil {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, err.Error())
	}
	if len(r.ArtifactInputs) != 0 {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, "artifact_inputs must be resolved before execution admission")
	}
	if r.EnvironmentID != "" {
		id, err := uuid.Parse(r.EnvironmentID)
		if err != nil || id == uuid.Nil || id.String() != r.EnvironmentID || r.Profile.Normalized() != ExecutionProfileStandard {
			return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionRuntimeInvalid, "environment_id requires a canonical UUID and the standard profile")
		}
	}
	if err := r.Profile.Validate(r.Runtime); err != nil {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionRuntimeInvalid, err.Error())
	}
	planLimits, ok := plan.ExecutionLimits()
	if !ok || !planLimits.Allowed {
		return ResolvedExecutionRequest{}, ErrExecutionsNotAllowed(plan)
	}
	if !plan.ExecutionExtensionsAllowed() && (r.UsesExtendedExecution() || r.EnvironmentID != "" || r.WorkflowID != "") {
		return ResolvedExecutionRequest{}, ErrExecutionExtensionsNotAllowed(plan)
	}
	if !r.Runtime.Valid() {
		return ResolvedExecutionRequest{}, executionInvalid(
			CodeExecutionRuntimeInvalid,
			fmt.Sprintf("runtime %q is not supported; use node22, node24, python312, or python313", r.Runtime),
		)
	}

	var source string
	var entrypoint string
	var files []ExecutionFile
	sourcePresent := strings.TrimSpace(r.Source) != ""
	bundlePresent := len(r.Files) != 0 || strings.TrimSpace(r.Entrypoint) != ""
	if sourcePresent && bundlePresent {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionSourceInvalid, "source cannot be combined with files or entrypoint")
	}
	switch {
	case sourcePresent:
		if strings.ContainsRune(r.Source, '\x00') {
			return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionSourceInvalid, "source must not contain NUL bytes")
		}
		if len(r.Source) > planLimits.MaxSourceBytes {
			return ResolvedExecutionRequest{}, executionPayloadTooLarge("source", planLimits.MaxSourceBytes, len(r.Source))
		}
		source = r.Source
	case bundlePresent:
		entrypoint = r.Entrypoint
		_, err := validateExecutionBundle(entrypoint, r.Files, planLimits.MaxSourceBytes)
		if err != nil {
			var tooLarge executionBundleTooLargeError
			if errors.As(err, &tooLarge) {
				return ResolvedExecutionRequest{}, executionPayloadTooLarge("bundle", planLimits.MaxSourceBytes, tooLarge.observed)
			}
			return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionSourceInvalid, err.Error())
		}
		files = cloneExecutionFiles(r.Files)
	default:
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionSourceInvalid, "source or a non-empty files bundle with entrypoint is required")
	}

	input := r.Input
	if len(input) == 0 {
		input = json.RawMessage("null")
	}
	if len(input) > planLimits.MaxInputBytes {
		return ResolvedExecutionRequest{}, executionPayloadTooLarge("input", planLimits.MaxInputBytes, len(input))
	}
	if !json.Valid(input) {
		return ResolvedExecutionRequest{}, executionInvalid(
			CodeExecutionPayloadInvalid,
			"input must be one complete JSON value",
		)
	}

	network, networkProblem := resolveExecutionNetwork(r.Network, plan)
	if networkProblem != nil {
		return ResolvedExecutionRequest{}, networkProblem
	}

	if err := ValidateExecutionOutputFiles(r.OutputFiles); err != nil {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, err.Error())
	}

	if r.ArtifactStorage != "" && r.ArtifactStorage != ExecutionArtifactInline && r.ArtifactStorage != ExecutionArtifactStored {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, "artifact_storage must be inline or stored")
	}
	if len(r.InputFiles) > ExecutionFileMaxInputs {
		return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, "too many input_files")
	}
	seenInputs := map[string]bool{}
	for _, file := range r.InputFiles {
		if !runfile.ValidPath(file.Path, ExecutionBundleMaxPathSize) || seenInputs[file.Path] || (file.FileID == "") == (file.GrantToken == "") || file.FileID != "" && !runfile.ValidID(file.FileID) {
			return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, "input_files require unique relative paths and exactly one file_id or grant_token")
		}
		for p := range seenInputs {
			if strings.HasPrefix(file.Path, p+"/") || strings.HasPrefix(p, file.Path+"/") {
				return ResolvedExecutionRequest{}, executionInvalid(CodeExecutionPayloadInvalid, "input file paths must not overlap")
			}
		}
		seenInputs[file.Path] = true
	}
	limits, problem := resolveExecutionLimits(r.Limits, planLimits.ForProfile(r.Profile))
	if problem != nil {
		return ResolvedExecutionRequest{}, problem
	}

	if r.Limits != nil && r.Limits.MaxArtifactBytes < 0 {
		return ResolvedExecutionRequest{}, executionLimitInvalid("max_artifact_bytes", "cannot be negative")
	}
	if r.ArtifactStorage == ExecutionArtifactStored && len(r.OutputFiles) > 0 {
		limits.MaxArtifactBytes = plan.ExecutionFileLimits().MaxOutputBytes
		if r.Limits != nil && r.Limits.MaxArtifactBytes != 0 {
			limits.MaxArtifactBytes = r.Limits.MaxArtifactBytes
		}
		if limits.MaxArtifactBytes > plan.ExecutionFileLimits().MaxOutputBytes {
			return ResolvedExecutionRequest{}, executionLimitExceeded("max_artifact_bytes", int(plan.ExecutionFileLimits().MaxOutputBytes), int(limits.MaxArtifactBytes))
		}
	} else if r.Limits != nil && r.Limits.MaxArtifactBytes != 0 {
		return ResolvedExecutionRequest{}, executionLimitInvalid("max_artifact_bytes", "requires stored output_files")
	}
	return ResolvedExecutionRequest{
		EnvironmentID:   r.EnvironmentID,
		ArtifactStorage: r.ArtifactStorage,
		Profile:         r.Profile.Normalized(),
		Runtime:         r.Runtime,
		Source:          source,
		Entrypoint:      entrypoint,
		Files:           files,
		OutputFiles:     append([]string(nil), r.OutputFiles...),
		Input:           append(json.RawMessage(nil), input...),
		ResultSchema:    append(json.RawMessage(nil), r.ResultSchema...),
		Limits:          limits,
		Network:         network,
	}, nil
}

type executionBundleTooLargeError struct {
	observed int
}

func (e executionBundleTooLargeError) Error() string {
	return "bundle exceeds the source-byte limit"
}

func validateExecutionBundle(entrypoint string, files []ExecutionFile, maxBytes int) (int, error) {
	if strings.TrimSpace(entrypoint) == "" {
		return 0, fmt.Errorf("entrypoint is required for a files bundle")
	}
	if len(files) == 0 {
		return 0, fmt.Errorf("files must contain at least one file")
	}
	if len(files) > ExecutionBundleMaxFiles {
		return 0, fmt.Errorf("bundle contains %d files; maximum is %d", len(files), ExecutionBundleMaxFiles)
	}
	seen := make(map[string]struct{}, len(files))
	total := 0
	entrypointFound := false
	for _, file := range files {
		clean, err := validateExecutionFilePath(file.Path)
		if err != nil {
			return 0, err
		}
		if _, ok := seen[clean]; ok {
			return 0, fmt.Errorf("bundle contains duplicate path %q", clean)
		}
		seen[clean] = struct{}{}
		if clean == entrypoint {
			entrypointFound = true
		}
		total += len(file.Content)
		if total > maxBytes {
			return total, executionBundleTooLargeError{observed: total}
		}
	}
	if clean, err := validateExecutionFilePath(entrypoint); err != nil {
		return 0, fmt.Errorf("invalid entrypoint: %w", err)
	} else if clean != entrypoint {
		return 0, fmt.Errorf("entrypoint must be normalized relative path")
	}
	for filePath := range seen {
		for parent := path.Dir(filePath); parent != "."; parent = path.Dir(parent) {
			if _, ok := seen[parent]; ok {
				return 0, fmt.Errorf("bundle path conflict: %q is both a file and a directory", parent)
			}
		}
	}
	if !entrypointFound {
		return 0, fmt.Errorf("entrypoint %q is not present in files", entrypoint)
	}
	if total == 0 {
		return 0, fmt.Errorf("bundle content must not be empty")
	}
	return total, nil
}

// ValidateExecutionBundle applies the same path, file-count, and byte-count
// checks used by API admission. Guest-side code calls this again before
// writing files, so a future transport cannot turn an untrusted manifest into
// a host path traversal.
func ValidateExecutionBundle(entrypoint string, files []ExecutionFile, maxBytes int) error {
	_, err := validateExecutionBundle(entrypoint, files, maxBytes)
	return err
}

func validateExecutionFilePath(value string) (string, error) {
	if value == "" || len(value) > ExecutionBundleMaxPathSize || strings.ContainsRune(value, '\x00') || strings.ContainsRune(value, '\\') {
		return "", fmt.Errorf("file path is empty, too long, or contains forbidden characters")
	}
	if strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("file path %q must be relative", value)
	}
	clean := path.Clean(value)
	if clean != value || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("file path %q must be a normalized relative path", value)
	}
	return clean, nil
}

func cloneExecutionFiles(files []ExecutionFile) []ExecutionFile {
	cloned := make([]ExecutionFile, len(files))
	for i, file := range files {
		cloned[i] = ExecutionFile{Path: file.Path, Content: append([]byte(nil), file.Content...)}
	}
	return cloned
}

func resolveExecutionLimits(requested *ExecutionLimitRequest, plan ExecutionPlanLimits) (ResolvedExecutionLimits, *Problem) {
	var class ExecutionClass
	if requested != nil {
		class = requested.Class
	}
	if !class.Valid() {
		return ResolvedExecutionLimits{}, executionLimitInvalid("execution_class", "must be standard or extended")
	}
	plan = plan.ForClass(class)
	if class.Normalized() == ExecutionClassStandard {
		class = ""
	}
	if !plan.Allowed {
		return ResolvedExecutionLimits{}, executionLimitInvalid("execution_class", "is unavailable for this plan")
	}

	limits := ResolvedExecutionLimits{
		Class:           class,
		TimeoutMS:       plan.DefaultTimeoutMS,
		MemoryMB:        plan.DefaultMemoryMB,
		CPUMillicores:   plan.DefaultCPUMillicores,
		EphemeralDiskMB: plan.DefaultEphemeralDiskMB,
		MaxOutputBytes:  plan.DefaultOutputBytes,
		PIDsMax:         plan.PIDsMax,
	}
	if requested == nil {
		return limits, nil
	}

	if requested.TimeoutMS < 0 || requested.MemoryMB < 0 || requested.CPUMillicores < 0 ||
		requested.EphemeralDiskMB < 0 || requested.MaxOutputBytes < 0 {
		return ResolvedExecutionLimits{}, executionInvalid(CodeExecutionLimitInvalid, "execution limits cannot be negative")
	}
	if requested.TimeoutMS != 0 {
		if requested.TimeoutMS < ExecutionTimeoutMinMS {
			return ResolvedExecutionLimits{}, executionLimitInvalid("timeout_ms", "must be at least 100")
		}
		if requested.TimeoutMS > plan.MaxTimeoutMS {
			return ResolvedExecutionLimits{}, executionLimitExceeded("timeout_ms", plan.MaxTimeoutMS, requested.TimeoutMS)
		}
		limits.TimeoutMS = requested.TimeoutMS
	}
	if requested.MemoryMB != 0 {
		if !ValidExecutionMemoryMB(requested.MemoryMB) {
			return ResolvedExecutionLimits{}, executionLimitInvalid("memory_mb", "must be one of 128, 256, 512, or 1024")
		}
		if requested.MemoryMB > plan.MaxMemoryMB {
			return ResolvedExecutionLimits{}, executionLimitExceeded("memory_mb", plan.MaxMemoryMB, requested.MemoryMB)
		}
		limits.MemoryMB = requested.MemoryMB
	}
	if requested.CPUMillicores != 0 {
		if !ValidAppCPUMillicores(requested.CPUMillicores) {
			return ResolvedExecutionLimits{}, executionLimitInvalid("cpu_millicores", "must be one of 250, 500, or 1000")
		}
		if requested.CPUMillicores > plan.MaxCPUMillicores {
			return ResolvedExecutionLimits{}, executionLimitExceeded("cpu_millicores", plan.MaxCPUMillicores, requested.CPUMillicores)
		}
		limits.CPUMillicores = requested.CPUMillicores
	}
	if requested.EphemeralDiskMB != 0 {
		if !ValidExecutionEphemeralDiskMB(requested.EphemeralDiskMB) {
			return ResolvedExecutionLimits{}, executionLimitInvalid("ephemeral_disk_mb", "must be one of 64, 128, 256, 512, 1024, or 2048")
		}
		if requested.EphemeralDiskMB > plan.MaxEphemeralDiskMB {
			return ResolvedExecutionLimits{}, executionLimitExceeded("ephemeral_disk_mb", plan.MaxEphemeralDiskMB, requested.EphemeralDiskMB)
		}
		limits.EphemeralDiskMB = requested.EphemeralDiskMB
	}
	if requested.MaxOutputBytes != 0 {
		if requested.MaxOutputBytes < ExecutionOutputMinBytes {
			return ResolvedExecutionLimits{}, executionLimitInvalid("max_output_bytes", "must be at least 1024")
		}
		if requested.MaxOutputBytes > plan.MaxOutputBytes {
			return ResolvedExecutionLimits{}, executionLimitExceeded("max_output_bytes", plan.MaxOutputBytes, requested.MaxOutputBytes)
		}
		limits.MaxOutputBytes = requested.MaxOutputBytes
	}

	return limits, nil
}

func executionInvalid(code, detail string) *Problem {
	return NewProblem(http.StatusUnprocessableEntity, code, "Invalid execution request", detail).
		WithDocs(docsBase + "/executions#request")
}

func executionLimitInvalid(field, detail string) *Problem {
	return executionInvalid(CodeExecutionLimitInvalid, field+" "+detail)
}

func executionPayloadTooLarge(field string, limit, observed int) *Problem {
	return NewProblem(
		http.StatusRequestEntityTooLarge,
		CodeExecutionPayloadTooLarge,
		"Execution payload too large",
		fmt.Sprintf("%s is %d bytes; this plan allows %d", field, observed, limit),
	).WithByteLimit(int64(limit), int64(observed)).WithDocs(docsBase + "/executions#limits")
}

func executionLimitExceeded(field string, limit, observed int) *Problem {
	return NewProblem(
		http.StatusForbidden,
		CodeExecutionLimitExceeded,
		"Execution limit exceeds plan",
		fmt.Sprintf("%s is %d; this plan allows %d", field, observed, limit),
	).WithLimit(int64(limit), int64(observed)).WithDocs(docsBase + "/executions#limits")
}

// ErrExecutionsNotAllowed is returned before persistence when the account plan
// cannot create disposable executions. Unknown plans use the same fail-closed
// response and are never treated as Free implicitly.
func ErrExecutionsNotAllowed(plan Plan) *Problem {
	return NewProblem(
		http.StatusForbidden,
		CodeExecutionsNotAllowed,
		"Executions are not available",
		fmt.Sprintf("plan %q does not include disposable one-shot executions", plan),
	).WithDocs(docsBase + "/plans")
}

// CodePlanLimitRunsPerDay refuses a Run while the account has admitted its
// plan's number of Runs in the last 24 hours.
const CodePlanLimitRunsPerDay = "plan_limit_runs_per_day"

// ErrExecutionRunsPerDay is the 429 for that refusal. A slot frees 24 hours
// after the oldest Run in the window was submitted.
func ErrExecutionRunsPerDay(plan Plan, limit, observed int) *Problem {
	return NewProblem(
		http.StatusTooManyRequests,
		CodePlanLimitRunsPerDay,
		"Daily run limit reached",
		fmt.Sprintf("the %s plan allows %d runs in any 24 hours; this would be run %d. Paid plans have no daily limit", plan, limit, observed),
	).WithLimit(int64(limit), int64(observed)).WithDocs(docsBase + "/plans")
}

// ErrExecutionExtensionsNotAllowed refuses a Run feature the plan lacks to an
// account that may create plain Runs.
func ErrExecutionExtensionsNotAllowed(plan Plan) *Problem {
	return NewProblem(
		http.StatusForbidden,
		CodeExecutionsNotAllowed,
		"Executions are not available",
		fmt.Sprintf("plan %q includes plain runs only; stored files, dependency environments, the extended class, tasks and workflows need Hobby or above", plan),
	).WithDocs(docsBase + "/plans")
}

// ExecutionStatus is the durable state machine exposed to callers.
type ExecutionStatus string

const (
	ExecutionStatusQueued      ExecutionStatus = "queued"
	ExecutionStatusRestoring   ExecutionStatus = "restoring"
	ExecutionStatusRunning     ExecutionStatus = "running"
	ExecutionStatusSucceeded   ExecutionStatus = "succeeded"
	ExecutionStatusFailed      ExecutionStatus = "failed"
	ExecutionStatusTimedOut    ExecutionStatus = "timed_out"
	ExecutionStatusOutOfMemory ExecutionStatus = "out_of_memory"
	ExecutionStatusCancelled   ExecutionStatus = "cancelled"
)

// Terminal reports whether no further state transition is allowed.
func (s ExecutionStatus) Terminal() bool {
	switch s {
	case ExecutionStatusSucceeded, ExecutionStatusFailed, ExecutionStatusTimedOut,
		ExecutionStatusOutOfMemory, ExecutionStatusCancelled:
		return true
	default:
		return false
	}
}

// Valid reports whether s is one of the durable execution states exposed by
// the API. It is used by list filters so an unknown value cannot silently
// produce an empty page.
func (s ExecutionStatus) Valid() bool {
	switch s {
	case ExecutionStatusQueued, ExecutionStatusRestoring, ExecutionStatusRunning,
		ExecutionStatusSucceeded, ExecutionStatusFailed, ExecutionStatusTimedOut,
		ExecutionStatusOutOfMemory, ExecutionStatusCancelled:
		return true
	default:
		return false
	}
}

// ExecutionStartPath is how a Run's VM started (ADR-171 amendment 6): restored
// from a template captured for its runtime and shape, or cold booted. Both
// paths run the same program in the same isolation; a template only starts
// sooner.
type ExecutionStartPath string

const (
	ExecutionStartPathTemplate ExecutionStartPath = "template"
	ExecutionStartPathColdBoot ExecutionStartPath = "cold_boot"
)

// Valid reports whether p is one of the two recorded start paths.
func (p ExecutionStartPath) Valid() bool {
	return p == ExecutionStartPathTemplate || p == ExecutionStartPathColdBoot
}

// ExecutionUsage contains bounded, billable measurements from the host. Guest
// self-reported usage is never authoritative.
type ExecutionUsage struct {
	WallTimeMS   int64 `json:"wall_time_ms"`
	CPUTimeMS    int64 `json:"cpu_time_ms"`
	PeakMemoryMB int   `json:"peak_memory_mb"`
}

// ExecutionFailure is safe caller-facing failure detail. Host paths, VMM
// command lines, and guest protocol frames must never appear in Message.
type ExecutionFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ExecutionResponse intentionally omits source and input. Result, stdout, and
// stderr share the admitted MaxOutputBytes budget.
type ExecutionResponse struct {
	Attribution        *RunAttribution            `json:"attribution,omitempty"`
	Task               *ExecutionTaskRef          `json:"task,omitempty"`
	EnvironmentID      string                     `json:"environment_id,omitempty"`
	WorkflowID         string                     `json:"workflow_id,omitempty"`
	StepLabel          string                     `json:"step_label,omitempty"`
	Profile            ExecutionProfile           `json:"profile"`
	RuntimeImageDigest string                     `json:"runtime_image_digest,omitempty"`
	Packages           map[string]string          `json:"packages,omitempty"`
	ID                 string                     `json:"id"`
	Status             ExecutionStatus            `json:"status"`
	Runtime            ExecutionRuntime           `json:"runtime"`
	Network            *ExecutionNetworkPolicy    `json:"network,omitempty"`
	Limits             ResolvedExecutionLimits    `json:"limits"`
	Artifacts          []ExecutionArtifact        `json:"artifacts,omitempty"`
	Result             json.RawMessage            `json:"result,omitempty"`
	ResultValidation   *ExecutionResultValidation `json:"result_validation,omitempty"`
	Stdout             string                     `json:"stdout,omitempty"`
	Stderr             string                     `json:"stderr,omitempty"`
	OutputTruncated    bool                       `json:"output_truncated"`
	ExitCode           *int                       `json:"exit_code,omitempty"`
	Usage              *ExecutionUsage            `json:"usage,omitempty"`
	Failure            *ExecutionFailure          `json:"failure,omitempty"`
	CreatedAt          string                     `json:"created_at"`
	StartedAt          *string                    `json:"started_at,omitempty"`
	// StartPath is set once the Run's VM has started; absent before that and
	// on Runs started before the platform recorded it.
	StartPath  ExecutionStartPath `json:"start_path,omitempty"`
	FinishedAt *string            `json:"finished_at,omitempty"`
	// OutputExpiredAt is when the result, stdout, stderr and inline artifacts
	// were cleared at the end of the plan's output window (ADR-171 amendment
	// 1). Status, failure and usage remain.
	OutputExpiredAt *string `json:"output_expired_at,omitempty"`
}

// ExecutionWorkflowStatusCounts counts runs in each lifecycle state within
// one caller-visible workflow.
type ExecutionWorkflowStatusCounts struct {
	Queued      int64 `json:"queued"`
	Restoring   int64 `json:"restoring"`
	Running     int64 `json:"running"`
	Succeeded   int64 `json:"succeeded"`
	Failed      int64 `json:"failed"`
	TimedOut    int64 `json:"timed_out"`
	OutOfMemory int64 `json:"out_of_memory"`
	Cancelled   int64 `json:"cancelled"`
}

// ExecutionWorkflowUsage aggregates host-measured usage across terminal runs.
// Peak memory is the maximum single-run peak, never the sum of concurrent runs.
type ExecutionWorkflowUsage struct {
	WallTimeMS   int64 `json:"wall_time_ms"`
	CPUTimeMS    int64 `json:"cpu_time_ms"`
	PeakMemoryMB int   `json:"peak_memory_mb"`
	OutputBytes  int64 `json:"output_bytes"`
}

// ExecutionWorkflowResponse provides lifecycle and usage totals for runs
// sharing one workflow id and visible to the authenticated Runs principal.
type ExecutionWorkflowResponse struct {
	WorkflowID   string                             `json:"workflow_id"`
	RunCount     int64                              `json:"run_count"`
	StatusCounts ExecutionWorkflowStatusCounts      `json:"status_counts"`
	Usage        ExecutionWorkflowUsage             `json:"usage"`
	Managed      []ManagedExecutionWorkflowResponse `json:"managed,omitempty"`
}

// ExecutionListResponse is the page returned by GET /v1/executions. Narrow
// Runs keys see only their key family's receipts; broad principals see the
// account's receipts. NextOffset is -1 when there is no following page.
// Source and input are never present in any item; terminal output follows
// the same bounded projection as a single execution read.
type ExecutionListResponse struct {
	Executions []ExecutionResponse `json:"executions"`
	Limit      int                 `json:"limit"`
	Offset     int                 `json:"offset"`
	NextOffset int                 `json:"next_offset"`
}
