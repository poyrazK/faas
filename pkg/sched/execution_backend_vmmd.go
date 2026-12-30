package sched

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executioncontract"
	"github.com/onebox-faas/faas/pkg/executionpayload"
	"github.com/onebox-faas/faas/pkg/executionproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// VmmdExecutionTransport is the small surface implemented by
// fcvm.ExecutionSession. Keeping the backend on an interface makes the
// coordinator testable without KVM while preserving the production ordering:
// restore/cold boot, resume hook, protocol exchange, then destroy.
type VmmdExecutionTransport interface {
	Execute(context.Context, executionproto.Request) (executionproto.Result, error)
	Destroy(context.Context) error
}

// VmmdExecutionRestoreFunc is supplied by the vmmd client/server integration.
// It must return only after a fresh jail has been restored or cold-booted and
// the resume hook has completed. It must not receive caller source or input.
type VmmdExecutionRestoreFunc func(context.Context, ExecutionRestoreRequest) (VmmdExecutionTransport, error)

// RoutedExecutionVMM is the production scheduler-side capability pair. The
// restore call creates the VM before payload dispatch; execute and destroy are
// pinned to the same node and instance returned by that call.
type RoutedExecutionVMM interface {
	RestoreExecution(context.Context, string, ExecutionRestoreRequest) (*ExecutionRestoreOutcome, error)
	ExecuteExecution(context.Context, string, string, executionproto.Request) (executionproto.Result, error)
	Destroy(context.Context, string, string) error
}

// NewRoutedVmmdExecutionBackend wires the coordinator to VMMRouter without
// exposing generated protobuf types. Callers must resolve NodeID and the
// immutable runtime machine fields before Restore is invoked; source/input
// remain inside the opaque payload decoder until Execute.
func NewRoutedVmmdExecutionBackend(router RoutedExecutionVMM, decode ExecutionPayloadDecoder) *VmmdExecutionBackend {
	return newRoutedVmmdExecutionBackend(router, normalizeExecutionPayloadDecoder(decode))
}

// NewRoutedVmmdExecutionBackendWithBundle is the bundle-capable constructor
// used by schedd once the authenticated v2 payload decoder is wired.
func NewRoutedVmmdExecutionBackendWithBundle(router RoutedExecutionVMM, decode ExecutionPayloadDecoderV2) *VmmdExecutionBackend {
	return newRoutedVmmdExecutionBackend(router, normalizeExecutionPayloadDecoder(decode))
}

func newRoutedVmmdExecutionBackend(router RoutedExecutionVMM, decoder executionPayloadDecoder) *VmmdExecutionBackend {
	return newVmmdExecutionBackend(func(ctx context.Context, request ExecutionRestoreRequest) (VmmdExecutionTransport, error) {
		if router == nil || request.NodeID == "" {
			return nil, ErrExecutionCoordinatorNotWired
		}
		outcome, err := router.RestoreExecution(ctx, request.NodeID, request)
		if err != nil {
			return nil, err
		}
		if outcome == nil || outcome.Instance == "" || outcome.Instance != request.ID {
			return nil, errors.New("sched: vmmd returned an unexpected execution instance")
		}
		return &routedVmmdExecutionTransport{
			router: router, nodeID: request.NodeID, instance: outcome.Instance, method: outcome.Method,
			outboundIntegrationIDs: append([]string(nil), request.OutboundIntegrationIDs...),
		}, nil
	}, decoder)
}

type routedVmmdExecutionTransport struct {
	router   RoutedExecutionVMM
	nodeID   string
	instance string
	// method is how vmmd says the VM came up; a refused or failed template
	// reads WakeColdBoot.
	method fcvm.WakeMethod
	// outboundIntegrationIDs is the immutable host-side restore grant. It
	// selects the full-duplex broker RPC but is never copied into the guest.
	outboundIntegrationIDs []string
}

func (t *routedVmmdExecutionTransport) coldBooted() bool { return t.method == fcvm.WakeColdBoot }

func (t *routedVmmdExecutionTransport) Execute(ctx context.Context, req executionproto.Request) (executionproto.Result, error) {
	return t.router.ExecuteExecution(ctx, t.nodeID, t.instance, req)
}

func (t *routedVmmdExecutionTransport) ExecuteWithOutput(ctx context.Context, req executionproto.Request, receive executionproto.OutputReceiver) (executionproto.Result, error) {
	if len(t.outboundIntegrationIDs) != 0 {
		req.OutboundEnabled = true
		broker, ok := t.router.(interface {
			ExecuteExecutionWithBroker(context.Context, string, string, executionproto.Request, executionproto.OutputReceiver) (executionproto.Result, error)
		})
		if !ok {
			return executionproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
				"Execution broker unavailable", "vmmd router does not support the Runs outbound broker")
		}
		return broker.ExecuteExecutionWithBroker(ctx, t.nodeID, t.instance, req, receive)
	}
	streaming, ok := t.router.(interface {
		ExecuteExecutionWithOutput(context.Context, string, string, executionproto.Request, executionproto.OutputReceiver) (executionproto.Result, error)
	})
	if !ok {
		return executionproto.Result{}, api.NewProblem(501, api.CodeNotImplemented,
			"Execution streaming unavailable", "vmmd router does not support live disposable execution output")
	}
	return streaming.ExecuteExecutionWithOutput(ctx, t.nodeID, t.instance, req, receive)
}

func (t *routedVmmdExecutionTransport) Destroy(ctx context.Context) error {
	return t.router.Destroy(ctx, t.nodeID, t.instance)
}

// ExecutionPayloadDecoder is the v1 source/input decoder kept for scheduler
// integrations that only understand single-file payloads.
type ExecutionPayloadDecoder func(context.Context, []byte, string) (source string, input json.RawMessage, err error)

// ExecutionPayloadDecoderV2 adds the authenticated ephemeral file bundle
// without breaking existing scheduler test seams and integrations.
type ExecutionPayloadDecoderV2 func(context.Context, []byte, string) (executionpayload.DecodedPayload, error)

type executionPayloadDecoder interface {
	decode(context.Context, []byte, string) (executionpayload.DecodedPayload, error)
}

type legacyPayloadDecoder ExecutionPayloadDecoder

func (f legacyPayloadDecoder) decode(ctx context.Context, sealed []byte, kid string) (executionpayload.DecodedPayload, error) {
	source, input, err := f(ctx, sealed, kid)
	return executionpayload.DecodedPayload{Source: source, Input: input}, err
}

type bundlePayloadDecoder ExecutionPayloadDecoderV2

func (f bundlePayloadDecoder) decode(ctx context.Context, sealed []byte, kid string) (executionpayload.DecodedPayload, error) {
	return f(ctx, sealed, kid)
}

func normalizeExecutionPayloadDecoder(value any) executionPayloadDecoder {
	switch decoder := value.(type) {
	case ExecutionPayloadDecoderV2:
		return bundlePayloadDecoder(decoder)
	case ExecutionPayloadDecoder:
		return legacyPayloadDecoder(decoder)
	case func(context.Context, []byte, string) (executionpayload.DecodedPayload, error):
		return bundlePayloadDecoder(decoder)
	case func(context.Context, []byte, string) (string, json.RawMessage, error):
		return legacyPayloadDecoder(decoder)
	default:
		return nil
	}
}

// VmmdExecutionBackend bridges the scheduler's opaque durable payload to the
// vmmd transport. It is deliberately inert until both restore and decode
// functions are wired by schedd startup.
type VmmdExecutionBackend struct {
	restore VmmdExecutionRestoreFunc
	decode  executionPayloadDecoder
}

func NewVmmdExecutionBackend(restore VmmdExecutionRestoreFunc, decode ExecutionPayloadDecoder) *VmmdExecutionBackend {
	return newVmmdExecutionBackend(restore, normalizeExecutionPayloadDecoder(decode))
}

// NewVmmdExecutionBackendWithBundle is the bundle-capable constructor for
// callers that have adopted the v2 authenticated payload decoder.
func NewVmmdExecutionBackendWithBundle(restore VmmdExecutionRestoreFunc, decode ExecutionPayloadDecoderV2) *VmmdExecutionBackend {
	return newVmmdExecutionBackend(restore, normalizeExecutionPayloadDecoder(decode))
}

func newVmmdExecutionBackend(restore VmmdExecutionRestoreFunc, decoder executionPayloadDecoder) *VmmdExecutionBackend {
	return &VmmdExecutionBackend{restore: restore, decode: decoder}
}

func (b *VmmdExecutionBackend) Restore(ctx context.Context, request ExecutionRestoreRequest) (ExecutionSession, error) {
	if b == nil || b.restore == nil || b.decode == nil {
		return nil, ErrExecutionCoordinatorNotWired
	}
	transport, err := b.restore(ctx, request)
	if err != nil {
		return nil, fmt.Errorf("sched: vmmd restore execution %s: %w", request.ID, err)
	}
	if transport == nil {
		return nil, errors.New("sched: vmmd returned nil execution transport")
	}
	return &vmmdExecutionSession{transport: transport, request: request, decode: b.decode}, nil
}

type vmmdExecutionSession struct {
	transport VmmdExecutionTransport
	request   ExecutionRestoreRequest
	decode    executionPayloadDecoder

	destroyMu sync.Mutex
	destroyed bool
}

// coldBooted reports that vmmd cold booted the guest, whatever the request
// attached.
func (s *vmmdExecutionSession) coldBooted() bool {
	reporter, ok := s.transport.(coldBootReporter)
	return ok && reporter.coldBooted()
}

type streamingVmmdExecutionTransport interface {
	VmmdExecutionTransport
	ExecuteWithOutput(context.Context, executionproto.Request, executionproto.OutputReceiver) (executionproto.Result, error)
}

func (s *vmmdExecutionSession) Execute(ctx context.Context, payload ExecutionPayload) (ExecutionOutcome, error) {
	return s.execute(ctx, payload, nil)
}

// ExecuteWithOutput is the optional live-output scheduler seam. If the
// routed vmmd client does not support the additive stream, it falls back to
// the existing unary exchange so mixed-version clusters remain usable.
func (s *vmmdExecutionSession) ExecuteWithOutput(ctx context.Context, payload ExecutionPayload, receive executionproto.OutputReceiver) (ExecutionOutcome, error) {
	return s.execute(ctx, payload, receive)
}

func (s *vmmdExecutionSession) execute(ctx context.Context, payload ExecutionPayload, receive executionproto.OutputReceiver) (ExecutionOutcome, error) {
	if s == nil || s.transport == nil || s.decode == nil {
		return ExecutionOutcome{}, ErrExecutionCoordinatorNotWired
	}
	s.destroyMu.Lock()
	destroyed := s.destroyed
	s.destroyMu.Unlock()
	if destroyed {
		return ExecutionOutcome{}, errors.New("sched: execution session destroyed")
	}
	defer clear(payload.Sealed)

	decoded, err := s.decode.decode(ctx, payload.Sealed, payload.KID)
	if err != nil {
		// Decoder errors may include key ids, storage paths, or partial
		// plaintext. The coordinator logs transport errors, so expose only a
		// fixed structural error at this boundary.
		return ExecutionOutcome{}, errors.New("sched: decode execution payload failed")
	}
	if decoded.EnvironmentID != s.request.EnvironmentID || decoded.Profile.Normalized() != s.request.Profile.Normalized() {
		return ExecutionOutcome{}, errors.New("sched: execution profile differs from sealed request")
	}
	resolved := api.ResolvedExecutionRequest{
		EnvironmentID: s.request.EnvironmentID,
		Profile:       s.request.Profile.Normalized(),
		Runtime:       s.request.Runtime, Source: decoded.Source,
		StoredInputs: decoded.StoredInputs, StoredOutputs: decoded.StoredOutputs,
		Entrypoint:  decoded.Entrypoint,
		Files:       append([]api.ExecutionFile(nil), decoded.Files...),
		OutputFiles: append([]string(nil), decoded.OutputFiles...),
		Input:       append(json.RawMessage(nil), decoded.Input...),
		Limits:      s.request.Limits, Network: api.ExecutionNetworkPolicy{Mode: s.request.NetworkMode},
	}
	wireRequest := executionproto.RequestFromResolvedExecution(s.request.ID, resolved)
	if wireRequest.UsesFileTransport() {
		wireRequest.Manifest = &executionproto.FileManifest{AccountID: s.request.AccountID, Inputs: decoded.StoredInputs, Outputs: decoded.StoredOutputs}
	}
	// The durable deadline includes queue and restore time. Never grant a
	// restored guest the full admitted timeout after a slow restore.
	if deadline, ok := ctx.Deadline(); ok {
		remainingMS := int(time.Until(deadline).Milliseconds())
		if remainingMS < wireRequest.TimeoutMS {
			wireRequest.TimeoutMS = remainingMS
		}
	}
	if wireRequest.TimeoutMS < api.ExecutionTimeoutMinMS {
		return ExecutionOutcome{Status: api.ExecutionStatusTimedOut, FailureCode: "timeout", FailureMessage: "execution timed out before guest dispatch"}, nil
	}
	if err := wireRequest.Validate(); err != nil {
		return ExecutionOutcome{}, errors.New("sched: execution request failed validation")
	}

	var result executionproto.Result
	if receive != nil || wireRequest.UsesFileTransport() {
		if streaming, ok := s.transport.(streamingVmmdExecutionTransport); ok {
			result, err = streaming.ExecuteWithOutput(ctx, wireRequest, receive)
			if err != nil && executionOutputUnavailable(err) && !wireRequest.UsesFileTransport() {
				result, err = s.transport.Execute(ctx, wireRequest)
			}
		} else if wireRequest.UsesFileTransport() {
			return ExecutionOutcome{}, errors.New("sched: file execution transport unavailable")
		} else {
			result, err = s.transport.Execute(ctx, wireRequest)
		}
	} else {
		result, err = s.transport.Execute(ctx, wireRequest)
	}
	if err != nil {
		return ExecutionOutcome{}, fmt.Errorf("sched: guest execution exchange: %w", err)
	}
	if err := result.Validate(wireRequest.MaxOutput); err != nil {
		return ExecutionOutcome{}, errors.New("sched: invalid execution output")
	}
	if result.Status == api.ExecutionStatusSucceeded && !api.ExecutionArtifactsMatch(decoded.OutputFiles, result.Artifacts) {
		return ExecutionOutcome{}, errors.New("sched: missing requested execution artifacts")
	}
	outcome := outcomeFromProtocolResult(result)
	if result.Status == api.ExecutionStatusSucceeded {
		validation, err := executioncontract.Validate(result.Result, decoded.ResultSchema)
		if err != nil {
			return ExecutionOutcome{}, err
		}
		outcome.ResultValidation = validation
	}
	return outcome, nil
}

func executionOutputUnavailable(err error) bool {
	problem := api.AsProblem(err)
	return problem != nil && problem.Code == api.CodeNotImplemented
}

func (s *vmmdExecutionSession) Destroy(ctx context.Context) error {
	if s == nil || s.transport == nil {
		return nil
	}
	s.destroyMu.Lock()
	defer s.destroyMu.Unlock()
	if s.destroyed {
		return nil
	}
	// A failed or still-running transport stop is not a retirement receipt.
	// Join concurrent callers and retain the ability to retry an idempotent stop.
	if err := s.transport.Destroy(ctx); err != nil {
		return err
	}
	s.destroyed = true
	return nil
}

func outcomeFromProtocolResult(result executionproto.Result) ExecutionOutcome {
	outcome := ExecutionOutcome{
		Status:          result.Status,
		Result:          append(json.RawMessage(nil), result.Result...),
		Artifacts:       api.CloneExecutionArtifacts(result.Artifacts),
		Stdout:          string(result.Stdout),
		Stderr:          string(result.Stderr),
		OutputTruncated: result.OutputTruncated,
		ExitCode:        result.ExitCode,
		Usage:           result.Usage,
	}
	if result.Status == api.ExecutionStatusSucceeded {
		return outcome
	}
	// The guest wire protocol requires a JSON value even on failure, using
	// null as its empty sentinel. Durable failed receipts have no result.
	// Keep non-null payloads for the coordinator to reject as malformed.
	if bytes.Equal(bytes.TrimSpace(outcome.Result), []byte("null")) {
		outcome.Result = nil
	}
	// Guest language errors are not safe public detail: they may contain source
	// snippets, filesystem paths, or secrets from a stack trace. Keep only a
	// closed code vocabulary and a fixed caller-facing message.
	switch result.Status {
	case api.ExecutionStatusTimedOut:
		outcome.FailureCode = "timeout"
		outcome.FailureMessage = "execution timed out"
	case api.ExecutionStatusOutOfMemory:
		outcome.FailureCode = "out_of_memory"
		outcome.FailureMessage = "execution exceeded its memory limit"
	case api.ExecutionStatusCancelled:
		outcome.FailureCode = "cancelled"
		outcome.FailureMessage = "execution was cancelled"
	default:
		if result.FailureCode == "output_limit" {
			outcome.FailureCode = "output_limit_exceeded"
			outcome.FailureMessage = "execution output exceeded the admitted byte limit"
			return outcome
		}
		if result.FailureCode == "artifact_invalid" {
			outcome.FailureCode = "artifact_invalid"
			outcome.FailureMessage = "a requested output file is missing or invalid"
			return outcome
		}
		if result.FailureCode == executionproto.FailureDiskFull {
			outcome.FailureCode = executionproto.FailureDiskFull
			outcome.FailureMessage = executionproto.DiskFullMessage
			return outcome
		}
		outcome.FailureCode = "guest_error"
		outcome.FailureMessage = "execution failed inside the isolated guest"
	}
	return outcome
}
