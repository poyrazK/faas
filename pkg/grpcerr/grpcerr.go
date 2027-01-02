// Package grpcerr bridges the platform's RFC 7807 error envelope
// (pkg/api/errors.go: Problem) and google.golang.org/grpc/status so that
// gRPC handlers can return the same stable Codes + Limit/Observed/DocsURL
// semantics that apid's REST surface already sends. ADR-013 names this
// adapter explicitly — every handler in pkg/vmmdgrpc routes its error
// returns through ToStatus and (for client-side demux) FromStatus.
//
// What's preserved across the wire:
//   - status.Code    (InvalidArgument / ResourceExhausted / NotFound / etc.)
//   - status.Message (human-readable; the platform's *Problem.Detail)
//   - status.Details (one google.protobuf.Struct carrying 'code', 'limit',
//     'observed', 'docs_url' — the four extra RFC 7807
//     fields the SPEC says every limit error must carry).
//
// What's NOT preserved:
//   - *Problem.Title (we encode in the message; clients display their own
//     title based on Code).
package grpcerr

import (
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// codeToGRPC translates the platform's stable Code* strings (api/errors.go) to
// google.rpc.Code. Codes we don't model fall through to Internal; if a caller
// needs a new Code-to-Code mapping they MUST add it here so all surfaces
// (HTTP + gRPC) stay aligned.
func codeToGRPC(code string) codes.Code {
	switch code {
	case api.CodePlanLimitApps,
		api.CodePlanLimitRAM,
		api.CodePlanLimitConcur,
		api.CodeSourceTooLarge,
		api.CodeAppLayerTooBig,
		api.CodeQuotaExhausted,
		api.CodeCapacity,
		api.CodeWaitForWarm,
		api.CodeSnapshotBackoff,
		api.CodeMirrorSlotAtCapacity:
		// CodeWaitForWarm (PR-D, issue #462) and CodeSnapshotBackoff
		// are 503s on the HTTP
		// surface and ResourceExhausted on gRPC. The gRPC code is
		// the lossy carrier — the HTTP status is re-derived from
		// api.StatusForCode on the FromStatus side. Shared class
		// with CodePlanLimitConcur is fine: the inverse-lift reads
		// the Code field on the Problem and dispatches the right
		// HTTP status (503 vs 429).
		return codes.ResourceExhausted
	case api.CodeConcurrencyThrottled:
		return codes.ResourceExhausted
	case api.CodeBuildUndetected,
		api.CodeValidation,
		api.CodeInvalidRef:
		return codes.InvalidArgument
	case api.CodeNotFound,
		api.CodeGitHubInstallNotFound:
		// CodeNotFound → HTTP 404 on the REST surface (StatusForCode in
		// pkg/api/errors.go); gRPC's equivalent is codes.NotFound, not
		// InvalidArgument. The previous mapping collapsed the two and
		// broke any client that tried to distinguish "wrong instance"
		// from "operator missing required field" via the gRPC code
		// (e.g. the SeccompStatus RPC's load-bearing test). Fix at the
		// grpcerr seam so every gRPC handler that emits api.CodeNotFound
		// picks up the correct wire code.
		return codes.NotFound
	case api.CodeNotImplemented:
		return codes.Unimplemented
	case api.CodeGitHubAccountConflict:
		return codes.AlreadyExists
	case api.CodeGitHubAppNotInstalled:
		return codes.NotFound
	case api.CodeGitHubInstallationChoiceRequired, api.CodeGitHubInstallationRequired:
		return codes.FailedPrecondition
	case api.CodeGitHubInstallationNotAccessible, api.CodeGitHubInstallationOwnerRequired, api.CodeGitHubOrgAdminRequired, api.CodeGitHubPermissionPending:
		return codes.PermissionDenied
	case api.CodeBuildOOM,
		api.CodeBuildTimeout:
		return codes.ResourceExhausted
	case api.CodeAppAdmissionUnavailable, api.CodeHTTPAdmissionUnavailable, api.CodeSourceRefUnavailable, api.CodeEgressCircuitUnavailable, api.CodeEgressCircuitDisabled,
		api.CodeInstanceFrozen:
		// CodeInstanceFrozen (ADR-1151): the gateway treats Unavailable as a
		// stale route and wakes the instance through schedd.
		return codes.Unavailable
	case api.CodeBeforeCheckpointFailed, api.CodeDatabaseCutoverFenced, api.CodeSandboxEgressProxyUnavailable, api.CodeSandboxCredentialBrokerUnsupported, api.CodeSandboxDockerUnavailable, api.CodeSandboxPrivateUnavailable, api.CodeSandboxBucketUnavailable, api.CodeEgressCircuitRevision, api.CodeEnvironmentQualificationUnconfirmed,
		api.CodeInstanceNotFreezable, api.CodeInstanceBusy, api.CodeFrozenInstanceRefused, api.CodeFrozenCompressUnavailable:
		return codes.FailedPrecondition
	case api.CodeBillingPastDue,
		api.CodeUnauthorized:
		return codes.PermissionDenied
	default:
		return codes.Internal
	}
}

// ToStatus wraps a Problem into a google.rpc.Status. The wire shape:
//
//	status.code    = grpc code from codeToGRPC(p.Code)
//	status.message = p.Title: p.Detail
//	status.details = ErrorInfo{...}
//
// ErrorInfo is the standard google.rpc detail type for structured code/limit
// fields — every gRPC ecosystem (incl. grpc-gateway, postman, grpcurl) knows
// to render it. We use it instead of Struct for forward compatibility.
func ToStatus(p *api.Problem) error {
	return ToStatusWithMetadata(p, nil)
}

// Wake-stage metadata (ADR-20261022184531): vmmd marks a wake failure that
// happened before the VM started, so schedd may place the wake elsewhere.
// It travels beside the Problem, never inside it, so no customer sees it.
const (
	MetadataWakeStage = "wake_stage"
	WakeStagePreStart = "pre_start"
)

// ToStatusWithMetadata is ToStatus plus extra ErrorInfo metadata. Keys the
// Problem itself fills (title, detail, limits, docs) win over extra.
func ToStatusWithMetadata(p *api.Problem, extra map[string]string) error {
	if p == nil {
		return nil
	}

	st := status.New(codeToGRPC(p.Code), statusMessage(p))
	ei := &errdetails.ErrorInfo{
		Reason: p.Code,
		// Metadata survives the round-trip; values are string-coerced because
		// ErrorInfo.Metadata only allows string values (rationale: this is a
		// generic error envelope; the Limit/Observed int64s lose two bits of
		// precision in the worst case but never more than Int63).
		Metadata: map[string]string{},
	}
	for key, value := range extra {
		ei.Metadata[key] = value
	}
	// Title and Detail travel separately so a Problem crossing several gRPC
	// hops (vmmd -> schedd -> gatewayd) arrives unchanged. production-us
	// hunt #4: lifting "Title: Detail" into both fields doubled the text at
	// every hop, and customers saw "Fixable CRITICAL ...: Fixable CRITICAL ...".
	if p.Title != "" {
		ei.Metadata["title"] = p.Title
	}
	if p.Detail != "" {
		ei.Metadata["detail"] = p.Detail
	}
	if p.DocsURL != "" {
		ei.Metadata["docs_url"] = p.DocsURL
	}
	if p.Limit != nil {
		ei.Metadata["limit"] = fmt.Sprintf("%d", *p.Limit)
	}
	if p.Observed != nil {
		ei.Metadata["observed"] = fmt.Sprintf("%d", *p.Observed)
	}

	withDetails, err := st.WithDetails(ei)
	if err != nil {
		// Failed to attach details; degrade gracefully to a plain status — the
		// platform's Code+Title still travels, the structured fields are lost.
		return st.Err()
	}
	return withDetails.Err()
}

// FromStatus is the inverse of ToStatus.
//
// Returns:
//   - (nil, true) for nil err.
//   - (nil, false) for errs that aren't *status.Status (e.g. plain errors).
//   - (*api.Problem, true) for Problems we produced — Code + Limit + Observed
//   - DocsURL populated from ErrorInfo.
//   - (synthetic Problem with Code="internal", false) for *status.Status from
//     outside this package — the caller's discriminator is the second return.
func FromStatus(err error) (*api.Problem, bool) {
	if err == nil {
		return nil, true
	}

	st, ok := status.FromError(err)
	if !ok {
		return nil, false
	}

	p := &api.Problem{
		Title: st.Message(),
	}

	for _, det := range st.Details() {
		ei, ok := det.(*errdetails.ErrorInfo)
		if !ok {
			continue
		}
		p.Code = ei.Reason
		if v, ok := ei.Metadata["docs_url"]; ok {
			p.DocsURL = v
		}
		if v, ok := ei.Metadata["limit"]; ok {
			var i int64
			if _, err := fmt.Sscanf(v, "%d", &i); err == nil {
				p.Limit = &i
			}
		}
		if v, ok := ei.Metadata["observed"]; ok {
			var i int64
			if _, err := fmt.Sscanf(v, "%d", &i); err == nil {
				p.Observed = &i
			}
		}
	}

	if p.Code == "" {
		// *status.Status from outside this package (no ErrorInfo). Caller
		// distinguishes via the second return; we still give them a uniform
		// Problem-shaped object rather than letting gRPC status leak.
		return &api.Problem{
			Code:   "internal",
			Status: http.StatusInternalServerError,
			Title:  st.Message(),
			Detail: st.Message(),
		}, false
	}

	// Recover the HTTP status from the stable Code so HTTP surfaces that render
	// the lifted Problem verbatim (gatewayd-internal's wake-denial path → WriteProblem)
	// emit the right status rather than WriteHeader(0). The gRPC code is lossy
	// (both 429 and 503 map to ResourceExhausted), so we key off the Code.
	p.Status = api.StatusForCode(p.Code)
	// ToStatus carries the human-readable cause in status.message. Preserve it
	// as Detail as well as Title so error wrapping and structured logs do not
	// collapse a remote failure to the stable code alone. A peer that sent the
	// fields separately gets them back exactly.
	p.Detail = st.Message()
	if title, ok := liftedField(st, "title"); ok {
		p.Title = title
		p.Detail = ""
	}
	if detail, ok := liftedField(st, "detail"); ok {
		p.Detail = detail
	}
	return p, true
}

// statusMessage is the human-readable status.message for p. A Problem whose
// Detail repeats its Title (one lifted by an older peer) is not doubled.
func statusMessage(p *api.Problem) string {
	switch {
	case p.Detail == "" || p.Detail == p.Title:
		return p.Title
	case p.Title == "":
		return p.Detail
	}
	return fmt.Sprintf("%s: %s", p.Title, p.Detail)
}

func liftedField(st *status.Status, key string) (string, bool) {
	for _, det := range st.Details() {
		if ei, ok := det.(*errdetails.ErrorInfo); ok {
			value, present := ei.Metadata[key]
			return value, present
		}
	}
	return "", false
}

// New builds an error compatible with this package from a few primitives.
// Convenience for handlers that synthesise error responses inline rather
// than constructing a *api.Problem first.
func New(c codes.Code, code, title, detail string) error {
	return ToStatus(&api.Problem{
		Title:  title,
		Status: int(c),
		Code:   code,
		Detail: detail,
	})
}

// IsCode is the predicate equivalent of status.Code(err) == c when err may
// already be a wrapped chain. Useful in handler tests.
func IsCode(err error, c codes.Code) bool {
	if err == nil {
		return c == codes.OK
	}
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	return st.Code() == c
}

// MetadataValue returns one ErrorInfo metadata value from a gRPC status
// error, such as MetadataWakeStage.
func MetadataValue(err error, key string) (string, bool) {
	st, ok := status.FromError(err)
	if !ok {
		return "", false
	}
	return liftedField(st, key)
}
