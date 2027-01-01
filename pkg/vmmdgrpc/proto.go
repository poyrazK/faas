// Proto ↔ fcvm adapters. Kept separate from server.go so each handler stays
// under the §Conventions 50-line limit and so every conversion is in one
// place if a future proto revision lands.

package vmmdgrpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc/status"

	"github.com/google/uuid"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/ociidentity"
	"github.com/onebox-faas/faas/pkg/runfile"
	"github.com/onebox-faas/faas/pkg/wakeownershipwire"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// deploymentIDFromContext (issue #463 / ADR-069 / PR-B AC #1) lifts
// the per-deployment UUID schedd stamped onto the inbound gRPC MD
// via wire.WithCorrelationOutgoing(x-faas-deployment-id) at the
// schedd engine's bootCtx seam (pkg/sched/engine.go:1379). Returns ""
// for legacy callers that don't stamp the MD (pre-PR-B schedd
// versions); the Instance.DeploymentID is left empty and the
// sidecar-init-failed dispatch skips the deploy-row flip on "".
// ctx must be the inbound server-side ctx (the value passed to the
// vmmdgrpc handler that owns the toWakeRequest / toColdBootRequest
// call). The reader tolerates nil ctx — it returns "" — so future
// callers (e.g. metal tests) can call the converters directly.
func deploymentIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	corr, _ := wire.CorrelationFromIncoming(ctx)
	return corr.DeploymentID
}

// jobBootRequestFromProto converts the scheduler's flat job envelope into
// the Manager request. Keeping validation here makes malformed callers fail
// before vmmd allocates a slot or stages any image bytes.
func jobBootRequestFromProto(req *vmmdpb.JobColdBootRequest) (fcvm.JobBootRequest, error) {
	if req == nil {
		return fcvm.JobBootRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing request", "request is required")
	}
	checks := []struct {
		value string
		name  string
	}{
		{req.GetInstance(), "instance"},
		{req.GetAccountId(), "account_id"},
		{req.GetNodeId(), "node_id"},
		{req.GetPlan(), "plan"},
		{req.GetRunId(), "run_id"},
		{req.GetImageRef(), "image_ref"},
		{req.GetKernelKey(), "kernel_key"},
		{req.GetBaseKey(), "base_key"},
		{req.GetLeaseToken(), "lease_token"},
	}
	for _, check := range checks {
		if check.value == "" {
			return fcvm.JobBootRequest{}, api.NewProblem(int(codes.InvalidArgument),
				api.CodeValidation, "Invalid job request", check.name+" is required")
		}
	}
	plan := api.Plan(req.GetPlan())
	if !plan.Valid() {
		return fcvm.JobBootRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid job request", "plan is invalid")
	}
	if len(req.GetCommand()) == 0 || len(req.GetCommand()) > 64 {
		return fcvm.JobBootRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid job request", "command must contain between 1 and 64 arguments")
	}
	if req.GetTaskIndex() < 0 || req.GetVcpuCount() < 1 || req.GetMemSizeMib() < 1 || req.GetTaskTimeoutSec() < 1 {
		return fcvm.JobBootRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid job request", "task_index, vcpu_count, mem_size_mib, and task_timeout_sec must be valid")
	}
	if req.GetTaskTimeoutSec() > fcvm.JobMaxTaskTimeoutSec {
		return fcvm.JobBootRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid job request", "task_timeout_sec exceeds the host limit")
	}
	interactive, problem := jobInteractiveFromProto(req)
	if problem != nil {
		return fcvm.JobBootRequest{}, problem
	}
	if problem := validateJobImageProcess(req); problem != nil {
		return fcvm.JobBootRequest{}, problem
	}
	return fcvm.JobBootRequest{
		Interactive:      interactive,
		ImageProcess:     req.GetImageProcess(),
		ProcessUser:      req.GetProcessUser(),
		ProcessWorkdir:   req.GetProcessWorkdir(),
		Instance:         req.GetInstance(),
		AccountID:        req.GetAccountId(),
		NodeID:           req.GetNodeId(),
		Plan:             plan,
		RunID:            req.GetRunId(),
		TaskIndex:        int(req.GetTaskIndex()),
		ImageRef:         req.GetImageRef(),
		KernelKey:        req.GetKernelKey(),
		BaseKey:          req.GetBaseKey(),
		Command:          append([]string(nil), req.GetCommand()...),
		Env:              cloneStringMap(req.GetEnv()),
		SealedEnvEntries: sealedFromProto(req.GetSealedEnv()),
		SecretsAppID:     req.GetSecretsAppId(),
		VcpuCount:        int(req.GetVcpuCount()),
		MemSizeMiB:       int(req.GetMemSizeMib()),
		TaskTimeoutSec:   int(req.GetTaskTimeoutSec()),
		LeaseToken:       req.GetLeaseToken(),
		Volumes:          jobVolumesFromProto(req.GetVolumes()),
	}, nil
}

// jobInteractiveFromProto validates ADR-1330's attach contract. The token
// digest stays in vmmd's rendezvous; only the TTY flag and the attach window
// reach the guest.
func jobInteractiveFromProto(req *vmmdpb.JobColdBootRequest) (*fcvm.JobInteractive, *api.Problem) {
	in := req.GetInteractive()
	if in == nil {
		return nil, nil
	}
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid interactive job", detail)
	}
	if !validAttachDigest(in.GetAttachTokenSha256()) {
		return nil, invalid("attach_token_sha256 must be a SHA-256 digest")
	}
	if req.GetTaskTimeoutSec() > fcvm.JobInteractiveMaxTaskTimeoutSec {
		return nil, invalid("task_timeout_sec exceeds the interactive session limit")
	}
	window := fcvm.JobInteractiveDefaultAttachTimeout
	switch seconds := in.GetAttachTimeoutSeconds(); {
	case seconds < 0:
		return nil, invalid("attach_timeout_seconds must not be negative")
	case seconds > 0:
		window = min(time.Duration(seconds)*time.Second, fcvm.JobInteractiveMaxAttachTimeout)
	}
	return &fcvm.JobInteractive{TTY: in.GetTty(), AttachTimeoutSec: int(window / time.Second)}, nil
}

// validateJobImageProcess checks ADR-1790's user and workdir overrides, which
// apply only to an image process.
func validateJobImageProcess(req *vmmdpb.JobColdBootRequest) *api.Problem {
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid job process", detail)
	}
	user, workdir := req.GetProcessUser(), req.GetProcessWorkdir()
	if !req.GetImageProcess() {
		if user != "" || workdir != "" {
			return invalid("process_user and process_workdir require image_process")
		}
		return nil
	}
	if len(user) > api.ImageRunUserMaxBytes || ociidentity.ValidateSpec(user) != nil {
		return invalid("process_user is not a valid user[:group]")
	}
	if err := api.ValidateImageRunWorkdir(workdir); err != nil {
		return invalid(err.Error())
	}
	return nil
}

func cloneStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// executionWakeRequestFromProto converts the payload-free execution restore
// envelope. The dedicated RPC accepts only catalog metadata and rejects an
// ordinary application snapshot so the networkless invariant is explicit at
// the vmmd trust boundary.
func executionWakeRequestFromProto(req *vmmdpb.RestoreExecutionRequest) (fcvm.ExecutionWakeRequest, error) {
	if req == nil {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "request is required")
	}
	if req.GetInstance() == "" || req.GetAccountId() == "" || req.GetKernelKey() == "" ||
		req.GetBaseKey() == "" || req.GetLayerKey() == "" {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "instance, account_id, kernel_key, base_key, and layer_key are required")
	}
	plan := api.Plan(req.GetPlan())
	if !plan.Valid() || !api.ExecutionRuntime(req.GetRuntime()).Valid() {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "plan or runtime is invalid")
	}
	if req.GetVcpuCount() < 1 || req.GetMemSizeMib() < 1 || req.GetCpuMillicores() < 1 {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "vcpu_count, mem_size_mib, and cpu_millicores must be positive")
	}
	if disk := int(req.GetEphemeralDiskMb()); disk != 0 && !api.ValidExecutionEphemeralDiskMB(disk) {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "ephemeral_disk_mb is not a supported size")
	}
	integrationIDs, err := api.NormalizeExecutionIntegrationIDs(req.GetOutboundIntegrationIds())
	if err != nil {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "outbound integration IDs are invalid")
	}
	leaseToken := req.GetLeaseToken()
	if len(integrationIDs) > 0 {
		parsedLease, parseErr := uuid.Parse(leaseToken)
		if parseErr != nil {
			return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
				api.CodeValidation, "Invalid execution restore request", "outbound integration IDs require a valid lease fence")
		}
		leaseToken = parsedLease.String()
	} else if leaseToken != "" {
		return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "lease fence requires outbound integration IDs")
	}
	egressAllow, err := executionEgressAllowFromProto(req)
	if err != nil {
		return fcvm.ExecutionWakeRequest{}, err
	}
	var snapshot *fcvm.Snapshot
	if ref := req.GetSnapshot(); ref != nil {
		if ref.GetNetworkless() == (len(egressAllow) > 0) {
			return fcvm.ExecutionWakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
				api.CodeValidation, "Invalid execution restore request", "the snapshot's network device does not match the execution's network")
		}
		snapshot = &fcvm.Snapshot{
			DeploymentID: ref.GetDeploymentId(), VMStatePath: ref.GetVmstatePath(),
			FCVersion: ref.GetFcVersion(), StorageKey: ref.GetStorageKey(),
			VMStateStorageKey: ref.GetVmstateStorageKey(), Networkless: ref.GetNetworkless(),
			MemBytes: ref.GetMemBytes(),
		}
	}
	return fcvm.ExecutionWakeRequest{
		Instance: req.GetInstance(), AccountID: req.GetAccountId(), Plan: plan,
		Runtime: req.GetRuntime(), KernelKey: req.GetKernelKey(),
		BaseKey: req.GetBaseKey(), LayerKey: req.GetLayerKey(), Snapshot: snapshot,
		VcpuCount: int(req.GetVcpuCount()), MemSizeMiB: int(req.GetMemSizeMib()),
		CPUMillicores: int(req.GetCpuMillicores()),
		LeaseToken:    leaseToken, OutboundIntegrationIDs: integrationIDs,
		EgressAllow: egressAllow, StartupCPUBoost: req.GetStartupCpuBoost(),
		EphemeralDiskMB: int(req.GetEphemeralDiskMb()),
	}, nil
}

// executionEgressAllowFromProto is an allowlist Run's domain names, or nil for
// a Run without a network (ADR-20261224160000).
func executionEgressAllowFromProto(req *vmmdpb.RestoreExecutionRequest) ([]string, error) {
	if len(req.GetEgressAllow()) == 0 {
		return nil, nil
	}
	allow, err := api.NormalizeExecutionNetworkAllow(req.GetEgressAllow())
	if err != nil {
		return nil, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution restore request", "egress_allow is invalid")
	}
	return allow, nil
}

// executionRequestFromProto lifts the post-restore execution envelope and
// applies the guest-boundary validation a second time. The source and input
// fields are copied so the generated protobuf message can be released as
// soon as the handler returns.
func executionRequestFromProto(req *vmmdpb.ExecuteExecutionRequest) (executionproto.Request, error) {
	if req == nil {
		return executionproto.Request{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution request", "request is required")
	}
	if req.GetInstance() == "" {
		return executionproto.Request{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution request", "instance is required")
	}
	if req.GetVersion() > uint32(^uint16(0)) {
		return executionproto.Request{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution request", "version is outside the supported range")
	}
	wireReq := executionproto.Request{
		EnvironmentID:   req.GetEnvironmentId(),
		Class:           api.ExecutionClass(req.GetExecutionClass()),
		Profile:         api.ExecutionProfile(req.GetProfile()),
		Version:         uint16(req.GetVersion()),
		ExecutionID:     req.GetExecutionId(),
		Runtime:         api.ExecutionRuntime(req.GetRuntime()),
		Source:          req.GetSource(),
		Entrypoint:      req.GetEntrypoint(),
		OutputFiles:     append([]string(nil), req.GetOutputFiles()...),
		Input:           append([]byte(nil), req.GetInput()...),
		TimeoutMS:       int(req.GetTimeoutMs()),
		MaxOutput:       int(req.GetMaxOutputBytes()),
		NetworkMode:     api.ExecutionNetworkMode(req.GetNetworkMode()),
		OutboundEnabled: req.GetOutboundEnabled(),
	}
	for _, file := range req.GetFiles() {
		wireReq.Files = append(wireReq.Files, api.ExecutionFile{Path: file.GetPath(), Content: append([]byte{}, file.GetContent()...)})
	}
	if err := decodeExecutionFileManifest(req, &wireReq); err != nil {
		return executionproto.Request{}, err
	}
	if err := wireReq.Validate(); err != nil {
		return executionproto.Request{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Invalid execution request", "request failed guest-boundary validation")
	}
	return wireReq, nil
}

func executionResponseFromResult(executionID string, result executionproto.Result) *vmmdpb.ExecuteExecutionResponse {
	failureCode, failureMessage := executionFailureForWire(result)
	resp := &vmmdpb.ExecuteExecutionResponse{
		ExecutionId:     executionID,
		Status:          string(result.Status),
		Result:          append([]byte(nil), result.Result...),
		OutputTruncated: result.OutputTruncated,
		FailureCode:     failureCode,
		FailureMessage:  failureMessage,
		Stdout:          append([]byte(nil), result.Stdout...),
		Stderr:          append([]byte(nil), result.Stderr...),
		WallTimeMs:      result.Usage.WallTimeMS,
		CpuTimeMs:       result.Usage.CPUTimeMS,
		PeakMemoryMb:    int32(result.Usage.PeakMemoryMB),
	}
	for _, artifact := range result.Artifacts {
		resp.Artifacts = append(resp.Artifacts, &vmmdpb.ExecutionArtifact{Name: artifact.Name, SizeBytes: int32(artifact.SizeBytes), Sha256: artifact.SHA256, Content: append([]byte{}, artifact.Content...), FileId: artifact.FileID})
	}
	if result.ExitCode != nil {
		resp.ExitCode = wrapperspb.Int32(int32(*result.ExitCode))
	}
	return resp
}

func executionFailureForWire(result executionproto.Result) (string, string) {
	if result.Status == api.ExecutionStatusSucceeded {
		return "", ""
	}
	switch result.Status {
	case api.ExecutionStatusTimedOut:
		return "timeout", "execution timed out"
	case api.ExecutionStatusOutOfMemory:
		return "out_of_memory", "execution exceeded its memory limit"
	case api.ExecutionStatusCancelled:
		return "cancelled", "execution was cancelled"
	default:
		if result.FailureCode == "artifact_invalid" {
			return "artifact_invalid", "a requested output file is missing or invalid"
		}
		if result.FailureCode == "output_limit" {
			return "output_limit", "execution output exceeded its byte limit"
		}
		if result.FailureCode == executionproto.FailureDiskFull {
			return executionproto.FailureDiskFull, executionproto.DiskFullMessage
		}
		return "guest_error", "execution failed inside the isolated guest"
	}
}

// withIncomingCorrelation makes the wire envelope available to wake timing
// emitters throughout Manager and JailerVMM, independently of OTel setup.
func withIncomingCorrelation(ctx context.Context) context.Context {
	if fields, ok := wire.CorrelationFromIncoming(ctx); ok {
		return wire.WithContext(ctx, fields)
	}
	return ctx
}

// toWakeRequest flattens CreateFromSnapshotRequest into an fcvm.WakeRequest.
// The caller resolves (app) here; vmmd stores none of it (ADR-014).
func toWakeRequest(ctx context.Context, req *vmmdpb.CreateFromSnapshotRequest) (fcvm.WakeRequest, error) {
	if wakeownershipwire.IncomingPresent(ctx) {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.FailedPrecondition), api.CodeEnvironmentQualificationUnconfirmed,
			"Native wake ownership unavailable", "Durable native incoming wake ownership is not implemented")
	}

	if req.GetInstance() == "" {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing instance", "instance is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#create")
	}
	app := req.GetApp()
	if app == nil {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing app", "AppSpec is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#appspec")
	}
	if problem := validateAppHealthcheck(app); problem != nil {
		return fcvm.WakeRequest{}, problem
	}
	snap := req.GetSnapshot()
	wr := fcvm.WakeRequest{
		Instance:   req.GetInstance(),
		KeepPaused: req.GetKeepPaused(),
		// issue #463 / ADR-069 / PR-B AC #1 — pull the deployment_id
		// schedd stamped onto the inbound gRPC MD so the vsock DGRAM
		// sidecar-init-failed dispatch can flip the deployments row
		// back to status='failed' on init exit. Empty for legacy
		// callers; the dispatch skips the flip on "".
		DeploymentID:  deploymentIDFromContext(ctx),
		BaseKey:       app.GetBaseKey(),
		LayerKey:      app.GetLayerKey(),
		VcpuCount:     int(app.GetVcpuCount()),
		MemSizeMiB:    int(app.GetMemSizeMib()),
		CPUMillicores: int(app.GetCpuMillicores()),
		// ADR-20261109172421: the busy-host share and the uncapped quota.
		CPUWeight:   int(app.GetCpuWeight()),
		CPUUncapped: app.GetCpuUncapped(),
		EgressMbit:  int(app.GetEgressMbit()),
		// ADR-20261101215228: negative values are ignored (plan bound).
		RequestConcurrency: max(0, int(app.GetRequestConcurrency())),
		SealedEnvEntries:   sealedFromProto(app.GetSealedEnv()),
		// Issue #395 / ADR-045: plaintext api_env channel. apid
		// enforces the per-plan EnvValueMaxBytes + EnvVarsMax
		// quota upstream; vmmd just forwards to StageAPIEnv which
		// writes /etc/faas/env.json on drive1. Empty slice = no
		// env.json file written (manifest env still flows in via
		// /etc/faas/app.json, the legacy path).
		APIEnvEntries: apiEnvFromProto(app.GetApiEnv()),
		// ADR-031: forward the per-app outbound IP allowlist on the
		// wake wire. apid parses + plan-gates + size-caps upstream;
		// vmmd translates CIDRs into netns.Config.EgressAllowlist on
		// Wake. Empty slice = no allowlist rule (current behaviour).
		EgressAllowlist:             app.GetEgressAllowlist(),
		EgressPorts:                 egressPortsFromWire(app.GetEgressPorts()),
		EgressRevision:              app.GetEgressRevision(),
		Quarantine:                  app.GetQuarantine(),
		IdentityReload:              app.GetIdentityReload(),
		PrivateNetworkCIDRs:         app.GetPrivateNetworkCidrs(),
		PrivateNetworkAllowedCIDRs:  app.GetPrivateNetworkAllowedCidrs(),
		PrivateNetworkFirewallRules: privateNetworkFirewallRulesFromProto(app.GetPrivateNetworkFirewallRules()),
		PrivateNetworkID:            app.GetPrivateNetworkId(),
		PrivateNetworkAddress:       app.GetPrivateNetworkAddress(),
		StaticEgressIP:              app.GetStaticEgressIp(),
		StaticEgressExcluded:        app.GetStaticEgressExcluded(),
		// tier-2 PR-B: schedd fans UpdateEgressAllowlist out by
		// app_id, so the live Instance needs to remember which app
		// it was woken for. The scheduler already knows the app
		// when it calls CreateFromSnapshot; passing it on the wire
		// means vmmd doesn't have to round-trip back to apid.
		AppID:                      app.GetAppId(),
		RehearsalRunID:             app.GetRehearsalRunId(),
		EnvironmentBranchContained: app.GetEnvironmentBranchContained(),
		// issue #301 / ADR-044 — Plan + AccountID thread the
		// apps-row context onto the wire so vmmd can land the VM
		// under the per-plan cgroup sub-slice
		// (faas-tenant.slice/<plan-slice>/<instance>) and label
		// the vmmd_cpu_throttle_seconds_total counter. Empty
		// Plan falls back to the legacy 2-level path
		// (ParentCgroupRoot/<instance>) for pre-#301 callers;
		// new callers must always populate this.
		Plan:      api.Plan(req.GetPlan()),
		AccountID: req.GetAccountId(),
		// Issue #460 / ADR-053 (PR-C): per-deployment override
		// port copied from app.GetPort(). The host's waitReady +
		// DNAT stay fixed on 8080 (ADR-009 +
		// guest/init/portnorm_linux.go); vmmd's forwarder uses
		// this port to dial the guest. 0 = legacy 8080 default
		// at the buildBridgeScript boundary.
		Port: int(app.GetPort()),
		// Per-deployment HTTP or gRPC readiness selection. Both
		// probe modes target <HostIP>:8080.
		HealthcheckPath:          app.GetHealthcheckPath(),
		ProbeHost:                app.GetProbeHost(),
		ReadVolumes:              readVolumesFromProto(app.GetVolumes()),
		HealthcheckGRPC:          app.GetHealthcheckGrpc(),
		HealthcheckGRPCService:   app.GetHealthcheckGrpcService(),
		ImageHealthcheckRequired: app.GetImageHealthcheckRequired(),
		RoutedPortRawTCP:         app.GetRoutedPortRawTcp(),
		ReadinessProbe:           json.RawMessage(app.GetReadinessProbeJson()),
		LivenessProbe:            json.RawMessage(app.GetLivenessProbeJson()),
		QuietPauseAfter:          quietPauseAfterFromWire(app.GetQuietPauseAfterMs()),
		IdleLadderEligible:       app.GetIdleLadderEligible(),
		IdleLadderGuardedPause:   app.GetIdleLadderGuardedPause(),
		// ADR-138: carry the per-app readiness budget to vmmd. 0 is
		// retained for pre-M3 callers, which use vmmd.readyTimeout.
		StartupDeadlineS:       int(app.GetStartupDeadlineS()),
		DisableStartupCPUBoost: app.GetDisableStartupCpuBoost(),
		ExecutionMode:          app.GetExecutionMode(),
		WorkerPushDelivery:     app.GetWorkerPushDelivery(),
		// Issue #470 / PR #470-FU-B: the runner id (e.g.
		// "node22") is forwarded verbatim so the vmmd can
		// stamp it on the live Instance and the framework_ready
		// DGRAM receipt path can label the
		// vmmd_guest_framework_warmup_seconds histogram by
		// runner. Empty falls back to "unknown" in the
		// histogram observer. Bounded cardinality (≤5 runner
		// ids today; the runner set is guest-init build-time).
		Runtime:       app.GetRuntime(),
		MainDependsOn: workloadDependenciesFromProto(app.GetMainDependsOn()),
		// Issue #463 / ADR-069 / PR-B: per-workload sidecar
		// wire. schedd populates AppSpec.sidecars from
		// deployment_sidecar_layers at wake time; vmmd turns
		// each entry into one FC Drive + one nested cgroup
		// scope. Empty slice = legacy single-workload path
		// (pre-PR-B callers). Additive per ADR-016.
		Sidecars: sidecarsFromProto(app.GetSidecars()),
		// BuildSpec (issue #473 / warm builder restore) marks a
		// snapshot restore as a builder VM and carries the export
		// directory + timeout through the same WakeRequest fields used
		// by CreateColdBoot. Without this, a restored builder would be
		// tracked as an app VM and Destroy could not export its result.
		ExportDir:       buildSpecExportDir(req.GetBuild()),
		BuildTimeoutSec: buildSpecTimeoutSec(req.GetBuild()),
	}
	if snap != nil {
		// #96 / ADR-025 axis 2 (slice 3) — mem_path is gone from the
		// proto. The StorageBackend is the only carrier for the mem
		// blob; if a caller hands us a SnapshotRef with an empty
		// StorageKey, fall back to cold-boot (the createcoldboot
		// branch) by leaving wr.Snapshot = nil. The Manager treats
		// nil Snapshot as cold-boot, which is exactly the
		// cold-boot-must-always-work guarantee (ADR-005).
		//
		// #121 / ADR-025 axis 2 slice 4 — vmstate_storage_key is the
		// canonical key the vmstate blob lives under when the new
		// StorageBackend carrier is used; vmstate_path is the legacy
		// host-path fallback (default-local single-box). Both flow
		// through unchanged so fcvm.Snapshot.Usable() can accept
		// either locator and pick the right resume path.
		if snap.GetStorageKey() == "" {
			return wr, nil
		}
		wr.Snapshot = &fcvm.Snapshot{
			VMStatePath:       snap.GetVmstatePath(),
			FCVersion:         snap.GetFcVersion(),
			StorageKey:        snap.GetStorageKey(),
			VMStateStorageKey: snap.GetVmstateStorageKey(),
			MemBytes:          snap.GetMemBytes(),
			CaptureID:         snap.GetCaptureId(),
			SealedKey:         snap.GetSealedKey(),
			SealedCache:       snap.GetSealedCache(),
		}
	}
	return wr, nil
}

// toMigrationWakeRequest adapts the migration-specific envelope into the
// normal snapshot wake path. Keeping one adapter means adoption receives the
// same environment, cgroup, network, and restore/fallback behavior as an
// ordinary CreateFromSnapshot call.
func toMigrationWakeRequest(ctx context.Context, req *vmmdpb.AdoptMigratedInstanceRequest) (fcvm.WakeRequest, error) {
	if req == nil {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing request", "request is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#adopt")
	}
	wr, err := toWakeRequest(ctx, &vmmdpb.CreateFromSnapshotRequest{
		Instance:  req.GetInstanceId(),
		App:       req.GetAppSpec(),
		Plan:      req.GetPlan(),
		AccountId: req.GetAccountId(),
		WakeId:    req.GetWakeId(),
		Snapshot: &vmmdpb.SnapshotRef{
			DeploymentId:      req.GetDeploymentId(),
			StorageKey:        req.GetMemStorageKey(),
			VmstateStorageKey: req.GetVmstateStorageKey(),
			FcVersion:         req.GetFcVersion(),
		},
	})
	if err != nil {
		return fcvm.WakeRequest{}, err
	}
	// A migration caller may not have propagated correlation metadata. The
	// explicit request field is authoritative for the Instance record.
	wr.DeploymentID = req.GetDeploymentId()
	return wr, nil
}

// toColdBootRequest flattens CreateColdBootRequest into an fcvm.WakeRequest
// with no snapshot. Same validations as toWakeRequest minus snapshot.
func toColdBootRequest(ctx context.Context, req *vmmdpb.CreateColdBootRequest) (fcvm.WakeRequest, error) {
	if wakeownershipwire.IncomingPresent(ctx) {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.FailedPrecondition), api.CodeEnvironmentQualificationUnconfirmed,
			"Native wake ownership unavailable", "Durable native incoming wake ownership is not implemented")
	}

	if req.GetInstance() == "" {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing instance", "instance is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#create")
	}
	app := req.GetApp()
	if app == nil {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument),
			api.CodeValidation, "Missing app", "AppSpec is required").
			WithDocs(wire.DocsBaseURL + "/vmmd#appspec")
	}
	if problem := validateAppHealthcheck(app); problem != nil {
		return fcvm.WakeRequest{}, problem
	}
	seedDrive, err := buildKitSeedDriveFromProto(req.GetBuild(), app.GetLayerKey())
	if err != nil {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid buildkit seed drive", err.Error()).WithDocs(wire.DocsBaseURL + "/vmmd#create")
	}
	cacheExportManifest, err := cacheExportManifestFromProto(req.GetBuild())
	if err != nil {
		return fcvm.WakeRequest{}, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid cache export manifest", err.Error()).WithDocs(wire.DocsBaseURL + "/vmmd#create")
	}
	return fcvm.WakeRequest{
		Instance: req.GetInstance(),
		// issue #463 / ADR-069 / PR-B AC #1 — see toWakeRequest's
		// comment. Cold-boot mirrors the deployment_id resolution
		// so deploy's first boot (which is the cold-boot path,
		// per spec §9.6) starts with the deployments row stamped
		// onto the live Instance, ready for the sidecar-init-failed
		// dispatch to flip on init exit.
		DeploymentID:     deploymentIDFromContext(ctx),
		BaseKey:          app.GetBaseKey(),
		LayerKey:         app.GetLayerKey(),
		VcpuCount:        int(app.GetVcpuCount()),
		MemSizeMiB:       int(app.GetMemSizeMib()),
		CPUMillicores:    int(app.GetCpuMillicores()),
		CPUWeight:        int(app.GetCpuWeight()),
		CPUUncapped:      app.GetCpuUncapped(),
		EgressMbit:       int(app.GetEgressMbit()),
		SealedEnvEntries: sealedFromProto(app.GetSealedEnv()),
		// Issue #395 / ADR-045: see toWakeRequest's APIEnvEntries
		// comment. Cold-boot mirrors the wake path so deploy's
		// first boot primes the same plaintext env layer.
		APIEnvEntries: apiEnvFromProto(app.GetApiEnv()),
		// ADR-031: see toWakeRequest for the rationale; cold-boot
		// mirrors it so deploy primes the same egress policy.
		EgressAllowlist:             app.GetEgressAllowlist(),
		EgressPorts:                 egressPortsFromWire(app.GetEgressPorts()),
		EgressRevision:              app.GetEgressRevision(),
		Quarantine:                  app.GetQuarantine(),
		PrivateNetworkCIDRs:         app.GetPrivateNetworkCidrs(),
		PrivateNetworkAllowedCIDRs:  app.GetPrivateNetworkAllowedCidrs(),
		PrivateNetworkFirewallRules: privateNetworkFirewallRulesFromProto(app.GetPrivateNetworkFirewallRules()),
		PrivateNetworkID:            app.GetPrivateNetworkId(),
		PrivateNetworkAddress:       app.GetPrivateNetworkAddress(),
		StaticEgressIP:              app.GetStaticEgressIp(),
		StaticEgressExcluded:        app.GetStaticEgressExcluded(),
		// tier-2 PR-B: see toWakeRequest. The cold-boot path is
		// the first boot of a deploy; setting AppID here means
		// the very first UpdateEgressAllowlist fan-out finds the
		// instance via m.live[].AppID without a separate
		// bootstrap path.
		AppID:                      app.GetAppId(),
		RehearsalRunID:             app.GetRehearsalRunId(),
		EnvironmentBranchContained: app.GetEnvironmentBranchContained(),
		// issue #301 / ADR-044 — see toWakeRequest. Cold-boot
		// mirrors Plan + AccountID so deploy's first boot on a
		// fresh VM lands under the per-plan cgroup sub-slice
		// and the throttle counter labels are populated.
		Plan:      api.Plan(req.GetPlan()),
		AccountID: req.GetAccountId(),
		// Issue #460 / ADR-053 (PR-C): see toWakeRequest for
		// rationale. Cold-boot mirrors the port so deploy's
		// first boot primes the same per-deployment override.
		Port: int(app.GetPort()),
		// Issue #460 / ADR-053, ADR-057 / PR-D: see
		// toWakeRequest. Cold-boot mirrors the healthcheck
		// path so deploy's first boot primes the same probe
		// semantics on the freshly-deployed app.
		HealthcheckPath:          app.GetHealthcheckPath(),
		ProbeHost:                app.GetProbeHost(),
		ReadVolumes:              readVolumesFromProto(app.GetVolumes()),
		HealthcheckGRPC:          app.GetHealthcheckGrpc(),
		HealthcheckGRPCService:   app.GetHealthcheckGrpcService(),
		ImageHealthcheckRequired: app.GetImageHealthcheckRequired(),
		RoutedPortRawTCP:         app.GetRoutedPortRawTcp(),
		ReadinessProbe:           json.RawMessage(app.GetReadinessProbeJson()),
		LivenessProbe:            json.RawMessage(app.GetLivenessProbeJson()),
		QuietPauseAfter:          quietPauseAfterFromWire(app.GetQuietPauseAfterMs()),
		IdleLadderEligible:       app.GetIdleLadderEligible(),
		IdleLadderGuardedPause:   app.GetIdleLadderGuardedPause(),
		// ADR-138: cold-boot mirrors the snapshot wake's readiness budget.
		StartupDeadlineS:       int(app.GetStartupDeadlineS()),
		DisableStartupCPUBoost: app.GetDisableStartupCpuBoost(),
		ExecutionMode:          app.GetExecutionMode(),
		WorkerPushDelivery:     app.GetWorkerPushDelivery(),
		// Issue #470 / PR #470-FU-B: see toWakeRequest.
		// Cold-boot mirrors the runtime so deploy's first
		// boot primes the same per-runner histogram labelling.
		Runtime:       app.GetRuntime(),
		MainDependsOn: workloadDependenciesFromProto(app.GetMainDependsOn()),
		// Issue #463 / ADR-069 / PR-B: see toWakeRequest.
		// Cold-boot mirrors the per-workload sidecar wire so
		// deploy's first boot stages the same drives +
		// cgroups as every subsequent wake.
		Sidecars: sidecarsFromProto(app.GetSidecars()),
		// BuildSpec (spec §4.5, ADR-003) marks the cold-boot as a
		// builder VM. vmmd remembers the export dir and its Destroy
		// runs the build-aware teardown (wait for exit, capture
		// exit code, copy /build/out/* + build-done.json). Without
		// this mapping the Manager records no export dir, builderd's
		// WaitForCompletion finds no artifacts, and every build fails
		// after the VM exits.
		ExportDir:       buildSpecExportDir(req.GetBuild()),
		BuildTimeoutSec: buildSpecTimeoutSec(req.GetBuild()),
		// ADR-20261118154632: a builder on a borrowed slot runs in
		// faas-borrowed.slice. CreateColdBoot refuses it first when this
		// node cannot.
		BorrowedBuilder: req.GetBuild().GetBorrowed() && buildSpecExportDir(req.GetBuild()) != "",
		// ADR-20261026091500: the built app's sealed registry
		// credentials, for the builder's FROM pulls.
		BuildRegistryCredentials: buildRegistryCredentialsFromProto(req.GetBuild()),
		BuildKitSeedDrive:        seedDrive,
		// ADR-20261110210000 slice 3j-3: the build a registry mirror pulls
		// for through secretd.
		BuildID: req.GetBuild().GetBuildId(),
		// ADR-20261029171525 amendment 2: a deferred cache export run's
		// build.json, staged on the build's drive before boot.
		CacheExportManifest: cacheExportManifest,
	}, nil
}

// cacheExportManifestFromProto returns a deferred cache export run's
// build.json (ADR-20261029171525 amendment 2). vmmd stages only a builder's
// manifest that asks for the cache export alone, so the field cannot turn a
// drive into an ordinary build.
func cacheExportManifestFromProto(b *vmmdpb.BuildSpec) ([]byte, error) {
	raw := b.GetCacheExportManifest()
	if len(raw) == 0 {
		return nil, nil
	}
	if b.GetExportDir() == "" {
		return nil, errors.New("vmmd: a cache export manifest needs a builder VM")
	}
	if len(raw) > api.BuildCacheExportManifestMaxBytes {
		return nil, fmt.Errorf("vmmd: cache export manifest is %d bytes (max %d)", len(raw), api.BuildCacheExportManifestMaxBytes)
	}
	var m api.BuildManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("vmmd: cache export manifest: %w", err)
	}
	if !m.CacheExportOnly || m.DeferCacheExport || !m.DependencyCache {
		return nil, errors.New("vmmd: cache export manifest must set cache_export_only and dependency_cache, and not defer_cache_export")
	}
	return raw, nil
}

// buildKitSeedDriveFromProto returns a builder's BuildKit seed copy
// (ADR-20261030122204). builderd writes it beside drive1, so vmmd accepts
// only an absolute, clean .ext4 path in drive1's directory that is not drive1.
func buildKitSeedDriveFromProto(b *vmmdpb.BuildSpec, layerKey string) (string, error) {
	seed := b.GetBuildkitSeedDrive()
	if seed == "" {
		return "", nil
	}
	if b.GetExportDir() == "" {
		return "", errors.New("vmmd: a buildkit seed drive needs a builder VM")
	}
	if !filepath.IsAbs(seed) || filepath.Clean(seed) != seed || !strings.HasSuffix(seed, ".ext4") {
		return "", fmt.Errorf("vmmd: buildkit seed drive %q must be an absolute, clean .ext4 path", seed)
	}
	if !filepath.IsAbs(layerKey) || seed == layerKey || filepath.Dir(seed) != filepath.Dir(layerKey) {
		return "", fmt.Errorf("vmmd: buildkit seed drive %q must sit beside the builder drive", seed)
	}
	return seed, nil
}

// buildRegistryCredentialsFromProto copies a builder's sealed registry
// credentials; vmmd opens them only while staging the builder's files.
func buildRegistryCredentialsFromProto(b *vmmdpb.BuildSpec) []fcvm.BuildRegistryCredential {
	creds := b.GetRegistryCredentials()
	if len(creds) == 0 {
		return nil
	}
	out := make([]fcvm.BuildRegistryCredential, 0, len(creds))
	for _, c := range creds {
		out = append(out, fcvm.BuildRegistryCredential{Registry: c.GetRegistry(), Username: c.GetUsername(), PasswordSealed: c.GetPasswordSealed()})
	}
	return out
}

func validateAppHealthcheck(app *vmmdpb.AppSpec) *api.Problem {
	if app.GetHealthcheckGrpc() && app.GetHealthcheckPath() != "" {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid readiness probe", "healthcheck_path and healthcheck_grpc are mutually exclusive")
	}
	if !app.GetHealthcheckGrpc() && app.GetHealthcheckGrpcService() != "" {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid readiness probe", "healthcheck_grpc_service requires healthcheck_grpc")
	}
	if utf8.RuneCountInString(app.GetHealthcheckGrpcService()) > api.GRPCHealthcheckServiceMaxLength {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation,
			"Invalid readiness probe", "healthcheck_grpc_service exceeds the 256 character limit")
	}
	return nil
}

// buildSpecExportDir extracts the export dir from an optional
// BuildSpec. Nil Build (app VMs) or an empty ExportDir both map to ""
// so the Manager keeps the plain-Destroy contract.
func buildSpecExportDir(b *vmmdpb.BuildSpec) string {
	if b == nil {
		return ""
	}
	return b.GetExportDir()
}

// buildSpecTimeoutSec extracts the builder's configured guest timeout. Zero
// preserves the legacy/default path; Manager.Wake applies the platform
// default for builder VMs before recording the lease.
func buildSpecTimeoutSec(b *vmmdpb.BuildSpec) int {
	if b == nil {
		return 0
	}
	return int(b.GetTimeoutSec())
}

// sealedFromProto converts a slice of vmmdpb.SealedSecret into the fcvm
// shape Manager.Wake consumes. Nil in -> nil out (the Manager treats
// nil and empty equivalently: no StageSecretsEnv call). We don't reject
// malformed rows here — the recipient + key validation already happened
// at apid's PUT, and the Manager will surface an Open failure on a
// truly bogus ciphertext.
func sealedFromProto(pbs []*vmmdpb.SealedSecret) []fcvm.SealedEnvEntry {
	if len(pbs) == 0 {
		return nil
	}
	out := make([]fcvm.SealedEnvEntry, 0, len(pbs))
	for _, p := range pbs {
		out = append(out, fcvm.SealedEnvEntry{
			Key:        p.GetKey(),
			Ciphertext: p.GetCiphertext(),
			SourceKey:  p.GetSourceKey(),
			Scope:      p.GetSecretScope(),
		})
	}
	return out
}

// apiEnvFromProto is the plaintext sibling of sealedFromProto (issue
// #395 / ADR-045). Mirrors the nil-in/nil-out shape — Manager.Wake
// treats nil and empty equivalently: no StageAPIEnv call. We don't
// re-validate key regex or byte cap here; apid's PUT handler enforces
// both against Limits.EnvVarsMax / Limits.EnvValueMaxBytes BEFORE the
// row reaches PG, so by the time the value arrives on the wire it's
// already trusted.
func apiEnvFromProto(pbs []*vmmdpb.APIEnvEntry) []fcvm.APIEnvEntry {
	if len(pbs) == 0 {
		return nil
	}
	out := make([]fcvm.APIEnvEntry, 0, len(pbs))
	for _, p := range pbs {
		out = append(out, fcvm.APIEnvEntry{
			Key:   p.GetKey(),
			Value: p.GetValue(),
		})
	}
	return out
}

// sidecarsFromProto (issue #463 / ADR-069 / PR-B) flattens the
// AppSpec.sidecars wire slice into fcvm.WorkloadSpec entries.
// Nil in / nil out matches sealedFromProto + apiEnvFromProto —
// the Manager treats nil and empty equivalently (legacy
// single-workload path).
//
// We don't re-validate name grammar, denylist, ram_mb range, or
// essential semantics here — schedd's caller (the wake path)
// already pulled the rows from deployment_sidecar_layers
// (which imaged stamped at build time after running the same
// gates), and the wire shape is a 1:1 mirror of those rows.
// vmmd trusts the wire as it trusts every other wake-field
// (the gRPC server runs on a unix socket reachable only by the
// faas group; ADR-014 / ADR-015).
func sidecarsFromProto(pbs []*vmmdpb.SidecarSpec) []fcvm.WorkloadSpec {
	if len(pbs) == 0 {
		return nil
	}
	out := make([]fcvm.WorkloadSpec, 0, len(pbs))
	for _, p := range pbs {
		sealedEnv := sealedFromProto(p.GetSealedEnv())
		sealedSecrets := sealedFromProto(p.GetSealedSecrets())
		startupProbe := sidecarProbeFromProto(p.GetStartupProbe())
		if startupProbe == nil {
			if test := p.GetStartupProbeTest(); len(test) > 0 {
				startupProbe = &api.SidecarProbe{
					Test:         append([]string(nil), test...),
					IntervalS:    int(p.GetStartupProbeIntervalS()),
					TimeoutS:     int(p.GetStartupProbeTimeoutS()),
					Retries:      int(p.GetStartupProbeRetries()),
					StartPeriodS: int(p.GetStartupProbeStartPeriodS()),
				}
			}
		}
		out = append(out, fcvm.WorkloadSpec{
			Name:           p.GetName(),
			Type:           p.GetType(),
			Image:          p.GetImage(),
			StorageKey:     p.GetStorageKey(),
			DriveID:        p.GetDriveSlot(),
			RamMB:          int(p.GetRamMb()),
			CPUMillicores:  int(p.GetCpuMillicores()),
			ScratchMB:      int(p.GetScratchMb()),
			DiskIOProfile:  p.GetDiskIoProfile(),
			Port:           int(p.GetPort()),
			Essential:      p.GetEssential(),
			StartupProbe:   startupProbe,
			LivenessProbe:  sidecarProbeFromProto(p.GetLivenessProbe()),
			ReadinessProbe: sidecarProbeFromProto(p.GetReadinessProbe()),
			SealedEnv:      sealedEnv,
			SealedSecrets:  sealedSecrets,
			DependsOn:      workloadDependenciesFromProto(p.GetDependsOn()),
		})
	}
	return out
}

func sidecarProbeFromProto(in *vmmdpb.SidecarProbeSpec) *api.SidecarProbe {
	if in == nil {
		return nil
	}
	out := &api.SidecarProbe{
		Test:             append([]string(nil), in.GetTest()...),
		PeriodS:          int(in.GetPeriodS()),
		IntervalS:        int(in.GetIntervalS()),
		TimeoutS:         int(in.GetTimeoutS()),
		FailureThreshold: int(in.GetFailureThreshold()),
		SuccessThreshold: int(in.GetSuccessThreshold()),
		InitialDelayS:    int(in.GetInitialDelayS()),
		Retries:          int(in.GetRetries()),
		StartPeriodS:     int(in.GetStartPeriodS()),
	}
	switch in.GetProbeType() {
	case "none":
		out.Test = []string{"NONE"}
	case "exec":
		if len(in.GetCommand()) > 0 {
			out.Exec = &api.SidecarExecProbe{Command: append([]string(nil), in.GetCommand()...)}
		}
	case "http":
		out.HTTPGet = &api.SidecarHTTPGetProbe{Path: in.GetPath(), Port: int(in.GetPort())}
	case "tcp":
		out.TCPSocket = &api.SidecarTCPSocketProbe{Port: int(in.GetPort())}
	case "grpc":
		out.GRPC = &api.SidecarGRPCProbe{Port: int(in.GetPort()), Service: in.GetGrpcService()}
	}
	return out
}

func workloadDependenciesFromProto(pbs []*vmmdpb.WorkloadDependency) []api.WorkloadDependency {
	if len(pbs) == 0 {
		return nil
	}
	out := make([]api.WorkloadDependency, 0, len(pbs))
	for _, p := range pbs {
		if p == nil {
			continue
		}
		out = append(out, api.WorkloadDependency{
			Name:      p.GetName(),
			Condition: api.WorkloadDependencyCondition(p.GetCondition()),
		})
	}
	return out
}

// wakeResponseFromInstance builds a WakeResponse from a just-woken instance.
// requestMethod is what the *caller* asked for (WAKE_RESTORE or
// WAKE_COLD_BOOT); the actual method reflects what Manager did (a restore
// that fell back reads WAKE_COLD_BOOT).
//
// ADR-051 Phase 4 / PR-D: when the wake was a cold boot and the host
// received a CharacterizationReport, it's shipped on the wire as a
// google.protobuf.Struct so schedd can persist the workload class via
// SetAppWorkloadClass. Restores leave Characterization nil (the class
// is inherited from the apps row captured in the original cold boot).
func wakeResponseFromInstance(instance string, req fcvm.WakeRequest, inst *fcvm.Instance, requestMethod vmmdpb.WakeMethod) *vmmdpb.WakeResponse {
	resp := &vmmdpb.WakeResponse{
		RehearsalRunId:                     inst.Net.RehearsalRunID,
		EnvironmentBranchContained:         inst.Net.EnvironmentBranchContained,
		BaseScanGrace:                      inst.BaseScanGrace,
		SupportsSecretAliases:              true,
		SupportsImageHealthcheck:           true,
		SupportsImageHealthcheckMonitoring: true,
		ImageHealthcheckVerified:           req.ImageHealthcheckRequired && inst.ImageHealthcheckRequired && !inst.Paused,
		Instance:                           instance,
		LeaseUid:                           int32(inst.Lease.UID),
		HostIp:                             addrOrEmpty(inst.Lease.HostIP),
		Netns:                              inst.Net.Netns,
		VethHost:                           inst.Net.VethHost,
		VethPeer:                           inst.Net.VethPeer,
		Method:                             wakeMethodFrom(inst.Method),
		RequestedMethod:                    requestMethod,
		// ADR-098 C11: phase-decomposed wake timings. RestoreMs is
		// 0 on cold boot (no /snapshot/load ran) and on any restore
		// that errored before /snapshot/load returned. NetnsTapMs
		// is stamped for both methods; the netns+TAP setup runs
		// every wake. GuestReadyMs is 0 on restore (the framework-
		// ready stamp is inherited from the original cold-boot's
		// row) and on cold-boot deadline-elapsed (guest never
		// reached ready). Schedd threads these onto the per-phase
		// wakePhaseDur histogram on the schedd side (issue #517 /
		// PR-C / ADR-064).
		RestoreMs:    inst.RestoreMs,
		NetnsTapMs:   inst.NetnsTapMs,
		GuestReadyMs: inst.GuestReadyMs,
		StartupOom:   inst.StartupOOM,
	}
	if requestMethod == vmmdpb.WakeMethod_WAKE_RESTORE && inst.Method == fcvm.WakeColdBoot {
		switch inst.RestoreFallbackReason {
		case fcvm.WakeReasonAfterRestoreFailed, fcvm.RestoreFallbackNodeLocal:
			resp.RestoreFallbackReason = inst.RestoreFallbackReason
		}
	}
	if inst.Method == fcvm.WakeColdBoot {
		if structVal, ok := characterizationToStruct(inst.Characterization); ok {
			resp.Characterization = structVal
		}
	}
	return resp
}

func wakeMethodFrom(m fcvm.WakeMethod) vmmdpb.WakeMethod {
	if m == fcvm.WakeRestore {
		return vmmdpb.WakeMethod_WAKE_RESTORE
	}
	return vmmdpb.WakeMethod_WAKE_COLD_BOOT
}

// characterizationToStruct encodes a CharacterizationReport as a
// google.protobuf.Struct for the WakeResponse wire. The zero-value
// report (the guest's deadline elapsed, no class observed) returns
// (nil, false) so the wire field stays unset and schedd's "fall
// back to scan-hint class" path runs unchanged. The encoding shape
// mirrors pkg/api.CharacterizationReport's JSON tags exactly —
// schedd decodes via json.Unmarshal into the same struct.
func characterizationToStruct(r api.CharacterizationReport) (*structpb.Struct, bool) {
	// Empty report = nothing useful to ship. ObservedClass is the
	// canonical "did the probe run" signal: empty means bind_timeout
	// or ack_timeout.
	if r.ObservedClass == "" && r.ObservedPort == 0 && r.ExitCode == 0 {
		return nil, false
	}
	m := map[string]any{
		"observed_class": r.ObservedClass,
		"observed_port":  r.ObservedPort,
		"exit_code":      r.ExitCode,
		"outbound_count": r.OutboundCount,
		"log_tail":       r.LogTail,
		"port_norm_mode": r.PortNormalizationMode,
	}
	if len(r.ListeningAddrs) > 0 {
		l := make([]any, len(r.ListeningAddrs))
		for i, a := range r.ListeningAddrs {
			l[i] = a
		}
		m["listening_addrs"] = l
	}
	// ADR-122 §D2 — endpoint discovery. The OpenAPIDoc field is
	// wire-additive; structpb.NewStruct accepts []byte as a base64
	// string when the underlying MapValue is marshalled to JSON,
	// matching the characterization_test.go round-trip. The
	// truncation flag is a bool (no omitempty on the vmmdgrpc side
	// because the structpb path always materialises the key).
	if len(r.OpenAPIDoc) > 0 {
		m["openapi_doc"] = r.OpenAPIDoc
	}
	m["openapi_doc_truncated"] = r.OpenAPIDocTruncated
	s, err := structpb.NewStruct(m)
	if err != nil {
		return nil, false
	}
	return s, true
}

// addrOrEmpty renders an addr as a string if valid; "" otherwise. Mirrors
// the netip.Addr.IsValid() guard so callers that hand us Lease.Zero /
// unset addr fields don't produce impossible literal strings.
func addrOrEmpty(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

// toEgressAllowlist parses the wire's repeated string of CIDR
// literals into the netip.Prefix slice Manager.UpdateEgressAllowlist
// consumes. The wire carries the same shape as
// AppSpec.egress_allowlist (field 7), so the renderer partition
// (prefix.Addr().Is4()) works unchanged. A malformed entry is
// rejected with a typed Problem: the DB trigger and the apid
// validator already enforce v4-or-v6 + non-/0 upstream — a bad
// entry here is a contract violation that the manager surfaces
// with InvalidArgument rather than silently dropping the rule.
func toEgressAllowlist(ss []string) ([]netip.Prefix, error) {
	if len(ss) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(ss))
	for _, s := range ss {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, api.NewProblem(int(codes.InvalidArgument),
				api.CodeValidation,
				"Invalid egress_allowlist entry",
				err.Error(),
			)
		}
		out = append(out, p)
	}
	return out, nil
}

func toPrivateNetworkCIDRs(ss []string) ([]netip.Prefix, error) {
	if len(ss) == 0 {
		return nil, nil
	}
	parsed, err := api.ValidatePrivateNetworkCIDRs(ss, api.PrivateNetworkAttachmentMaxCIDRs)
	if err != nil {
		return nil, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private_network_cidrs", err.Error())
	}
	return parsed, nil
}

func toPrivateNetworkFirewallRules(raw []*vmmdpb.PrivateNetworkFirewallRule, networks []netip.Prefix, memberAddress string) ([]api.PrivateNetworkFirewallRule, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	network, err := privateNetworkFirewallCIDR(networks, memberAddress)
	if err != nil {
		return nil, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private network firewall rules", err.Error())
	}
	rules := make([]api.PrivateNetworkFirewallRule, 0, len(raw))
	for _, rule := range raw {
		if rule == nil {
			return nil, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private network firewall rule", "rule cannot be null")
		}
		rules = append(rules, api.PrivateNetworkFirewallRule{
			Direction: rule.GetDirection(), Protocol: rule.GetProtocol(),
			CIDRs: append([]string(nil), rule.GetCidrs()...), Ports: append([]string(nil), rule.GetPorts()...),
		})
	}
	validated, err := api.ValidatePrivateNetworkFirewallRules(rules, network)
	if err != nil {
		return nil, api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid private network firewall rules", err.Error())
	}
	return validated, nil
}

// Peer destinations can sort before the member's own subnet. Firewall rules
// retain the owning subnet as their baseline regardless of route ordering.
func privateNetworkFirewallCIDR(networks []netip.Prefix, memberAddress string) (netip.Prefix, error) {
	if memberAddress == "" {
		if len(networks) == 1 {
			return networks[0], nil
		}
		return netip.Prefix{}, errors.New("firewall rules require a member address when multiple private network CIDRs are present")
	}
	address, err := netip.ParseAddr(memberAddress)
	if err != nil || !address.Is4() {
		return netip.Prefix{}, errors.New("private_network_address must be an IPv4 address")
	}
	for _, network := range networks {
		if network.Contains(address) {
			return network, nil
		}
	}
	return netip.Prefix{}, errors.New("private_network_address is outside the private network CIDRs")
}

func privateNetworkFirewallRulesFromProto(raw []*vmmdpb.PrivateNetworkFirewallRule) []api.PrivateNetworkFirewallRule {
	if len(raw) == 0 {
		return nil
	}
	out := make([]api.PrivateNetworkFirewallRule, 0, len(raw))
	for _, rule := range raw {
		if rule == nil {
			continue
		}
		out = append(out, api.PrivateNetworkFirewallRule{
			Direction: rule.GetDirection(), Protocol: rule.GetProtocol(),
			CIDRs: append([]string(nil), rule.GetCidrs()...), Ports: append([]string(nil), rule.GetPorts()...),
		})
	}
	return out
}

// egressPortsFromWire converts the proto extra egress ports (ADR-361),
// dropping values that cannot be TCP ports. Forbidden ports are filtered
// again where the policy is rendered.
func egressPortsFromWire(ports []uint32) []uint16 {
	out := make([]uint16, 0, len(ports))
	for _, p := range ports {
		if p >= 1 && p <= 65535 {
			out = append(out, uint16(p))
		}
	}
	return out
}

// maxQuietPauseAfter bounds a caller-supplied quiet pause delay. A longer
// one is pointless: the reaper parks an idle function long before it.
const maxQuietPauseAfter = time.Hour

// quietPauseAfterFromWire converts AppSpec.quiet_pause_after_ms (ADR-1151).
// Zero, negative and out-of-range values keep the instance running between
// requests rather than failing the wake.
func quietPauseAfterFromWire(ms int64) time.Duration {
	d := time.Duration(ms) * time.Millisecond
	if ms <= 0 || d > maxQuietPauseAfter {
		return 0
	}
	return d
}

func decodeExecutionFileManifest(req *vmmdpb.ExecuteExecutionRequest, wire *executionproto.Request) error {
	if len(req.GetPrivateFileManifest()) == 0 {
		if wire.Version == executionproto.FileVersion {
			return status.Error(codes.InvalidArgument, "file manifest required")
		}
		return nil
	}
	if wire.Version < executionproto.FileVersion || len(req.GetPrivateFileManifest()) > api.ExecutionContractSchemaMaxBytes {
		return status.Error(codes.InvalidArgument, "invalid file manifest")
	}
	var manifest executionproto.FileManifest
	if json.Unmarshal(req.GetPrivateFileManifest(), &manifest) != nil || !runfile.ValidOwnerID(manifest.AccountID) {
		return status.Error(codes.InvalidArgument, "invalid file manifest")
	}
	wire.Manifest = &manifest
	wire.MaxArtifactBytes = req.GetMaxArtifactBytes()
	for _, ref := range manifest.Inputs {
		wire.InputFiles = append(wire.InputFiles, ref.Descriptor)
	}
	for _, ref := range manifest.Outputs {
		wire.StoredOutputs = append(wire.StoredOutputs, ref.Descriptor)
	}
	return nil
}
