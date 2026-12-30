// Package executionproto defines the authenticated host/guest wire contract
// for disposable one-shot executions.
//
// The connection is a Firecracker vsock stream. The host must establish the
// stream only after a restore/cold-boot path has completed the resume hook.
// One request frame is followed by bounded stdout/stderr frames and exactly
// one terminal result frame. A connection is never reused for another
// execution.
package executionproto

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/runenv"
	"github.com/onebox-faas/faas/pkg/runfile"
)

const (
	// Version is incremented for incompatible changes to the request/result
	// envelope. The frame header itself stays compatible with the existing
	// Firecracker vsock framing used by vmmd.
	Version uint16 = 1
	// ArtifactVersion fails closed on old vmmd/guest binaries. Legacy runs use v1.
	ArtifactVersion uint16 = 2
	ProfileVersion  uint16 = 3

	// VsockPort is the guest listener reserved for one-shot executions. It is
	// intentionally distinct from resume (1024), characterization/job exit
	// (1026), framework-ready (1027), liveness/job control (1028), and health
	// check (1029).
	VsockPort uint32 = 1030

	FrameRequest uint32 = 1
	FrameStdout  uint32 = 2
	FrameStderr  uint32 = 3
	FrameResult  uint32 = 4
	FrameError   uint32 = 5
	// FrameOutboundCall and FrameOutboundResponse are the guest-to-host
	// capability broker. They are meaningful only for an execution restored
	// with an explicit integration allowlist.
	FrameOutboundCall     uint32 = 6
	FrameOutboundResponse uint32 = 7

	frameHeaderBytes = 8 // 4-byte BE type + 4-byte BE body length
	// MaxFrameBytes bounds a single allocation on both sides. Stream output is
	// chunked by OutputWriter, while a result/request can be larger than one
	// ordinary log line but never larger than the platform's hard output cap.
	MaxFrameBytes = api.ExecutionOutputHardMaxBytes + 64*1024
	// MaxRequestBytes is deliberately above the independent source, bundle, and
	// input plaintext caps plus JSON/base64 escaping overhead. The admission
	// layer remains authoritative for plan-specific limits.
	MaxRequestBytes = 4*api.ExecutionPlaintextFieldMaxBytes + 64*1024
	// MaxExecutionIDBytes keeps malformed callers from turning an identifier
	// into an unbounded allocation or log field.
	MaxExecutionIDBytes = 128
	// MaxFailureMessageBytes prevents a language/runtime error from becoming a
	// second unbounded output channel. The host maps it to a safe public detail.
	MaxFailureMessageBytes = 512

	// FailureDiskFull is a Run that used up its ephemeral_disk_mb. Hosts from
	// before the code report it as guest_error.
	FailureDiskFull = "disk_full"
	// DiskFullMessage is the caller-safe message for FailureDiskFull.
	DiskFullMessage = "the execution's disk is full; ask for a larger ephemeral_disk_mb or write less"
	// Outbound calls have a separate budget from stdout/result/artifacts. The
	// limits are intentionally much smaller than MaxFrameBytes, which also
	// carries execution source and bundles.
	MaxOutboundBodyBytes   = 1 << 20
	MaxOutboundPathBytes   = 2048
	MaxOutboundHeaderBytes = 8 << 10
	MaxOutboundHeaderCount = 16
	MaxOutboundTotalBytes  = 8 << 20
	MaxOutboundCalls       = 128
	// streamChunkBytes keeps writes responsive to cancellation and makes the
	// shared output budget enforceable before any single write allocates a huge
	// frame.
	streamChunkBytes = 64 * 1024
)

var (
	ErrAlreadyUsed           = errors.New("execution protocol: session already used")
	ErrInvalidRequest        = errors.New("execution protocol: invalid request")
	ErrInvalidResult         = errors.New("execution protocol: invalid result")
	ErrFrameTooLarge         = errors.New("execution protocol: frame too large")
	ErrOutputLimitExceeded   = errors.New("execution protocol: output limit exceeded")
	ErrUnexpectedFrame       = errors.New("execution protocol: unexpected frame")
	ErrGuestExecutionFailed  = errors.New("execution protocol: guest execution failed")
	ErrOutboundLimitExceeded = errors.New("execution protocol: outbound broker limit exceeded")
	ErrOutboundNotAuthorized = errors.New("execution protocol: outbound integration is not authorized")
)

// Request is the only payload sent across the host/guest boundary. Source and
// Input are plaintext here by design: callers persist them encrypted, and the
// vmmd adapter decrypts them in host memory immediately before this request is
// sent to the already-restored disposable guest.
type Request struct {
	EnvironmentID    string                   `json:"environment_id,omitempty"`
	Class            api.ExecutionClass       `json:"execution_class,omitempty"`
	InputFiles       []runfile.Descriptor     `json:"input_files,omitempty"`
	StoredOutputs    []runfile.Descriptor     `json:"stored_outputs,omitempty"`
	MaxArtifactBytes int64                    `json:"max_artifact_bytes,omitempty"`
	Manifest         *FileManifest            `json:"-"`
	HostFiles        *HostFileIO              `json:"-"`
	GuestFiles       *GuestFileIO             `json:"-"`
	Profile          api.ExecutionProfile     `json:"profile,omitempty"`
	Version          uint16                   `json:"version"`
	ExecutionID      string                   `json:"execution_id"`
	Runtime          api.ExecutionRuntime     `json:"runtime"`
	Source           string                   `json:"source,omitempty"`
	Entrypoint       string                   `json:"entrypoint,omitempty"`
	Files            []api.ExecutionFile      `json:"files,omitempty"`
	OutputFiles      []string                 `json:"output_files,omitempty"`
	Input            json.RawMessage          `json:"input"`
	TimeoutMS        int                      `json:"timeout_ms"`
	MaxOutput        int                      `json:"max_output_bytes"`
	NetworkMode      api.ExecutionNetworkMode `json:"network_mode"`
	// OutboundEnabled exposes the short-lived loopback helper only when a
	// scheduler restored this Run with at least one explicit integration grant.
	// No grant IDs or bearer material cross the guest boundary.
	OutboundEnabled bool `json:"outbound_enabled,omitempty"`
	// OutboundRelay tells the guest that vmmd serves the streaming app relay
	// for this Run (ADR-990), so GREGALE_OUTBOUND_URL points at guest-init's
	// relay instead of the buffered broker helper. Older guests ignore it.
	OutboundRelay bool `json:"outbound_relay,omitempty"`
}

// Result is the terminal guest report. Stdout and Stderr are carried in
// separate stream frames and are populated by Client.Execute after the final
// result frame arrives.
type Result struct {
	Status          api.ExecutionStatus     `json:"status"`
	Artifacts       []api.ExecutionArtifact `json:"artifacts,omitempty"`
	Result          json.RawMessage         `json:"result,omitempty"`
	OutputTruncated bool                    `json:"output_truncated"`
	ExitCode        *int                    `json:"exit_code,omitempty"`
	FailureCode     string                  `json:"failure_code,omitempty"`
	FailureMessage  string                  `json:"failure_message,omitempty"`
	Usage           api.ExecutionUsage      `json:"usage,omitempty"`
	Stdout          []byte                  `json:"-"`
	Stderr          []byte                  `json:"-"`
}

// OutputReceiver observes one bounded stdout/stderr frame as it arrives from
// the guest. The receiver runs on the protocol reader goroutine, so returning
// an error stops the exchange and lets the caller tear down the disposable VM.
// Stream is one of "stdout" or "stderr" and chunk is owned by the caller only
// for the duration of the callback.
type OutputReceiver func(ctx context.Context, stream string, chunk []byte) error

// OutboundRequest is the only request shape available to an execution guest.
// It deliberately has no origin, headers, credentials, or proxy field.
type OutboundRequest struct {
	ID            uint64 `json:"id"`
	IntegrationID string `json:"integration_id"`
	Method        string `json:"method"`
	Path          string `json:"path"`
	Body          []byte `json:"body,omitempty"`
}

// OutboundResponse contains only the bounded provider response fields exposed
// by the host broker. Header names are a fixed safe allowlist.
type OutboundResponse struct {
	ID      uint64            `json:"id"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    []byte            `json:"body,omitempty"`
}

// OutboundBroker is implemented by the host-side transport. Calls return
// only response data; the signing assertion remains outside the guest API.
type OutboundBroker interface {
	Call(context.Context, OutboundRequest) (OutboundResponse, error)
}

// OutboundCallFunc is the callback form used by the vmmd/scheduler bridge.
type OutboundCallFunc func(context.Context, OutboundRequest) (OutboundResponse, error)

func (r OutboundRequest) Validate() error {
	if r.ID == 0 || r.ID > MaxOutboundCalls {
		return fmt.Errorf("%w: invalid outbound call ID", ErrInvalidRequest)
	}
	if _, err := api.NormalizeExecutionIntegrationIDs([]string{r.IntegrationID}); err != nil {
		return fmt.Errorf("%w: invalid outbound integration ID", ErrInvalidRequest)
	}
	switch r.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE":
	default:
		return fmt.Errorf("%w: unsupported outbound method", ErrInvalidRequest)
	}
	if r.Path == "" || len(r.Path) > MaxOutboundPathBytes || r.Path[0] != '/' || strings.HasPrefix(r.Path, "//") || strings.ContainsAny(r.Path, "\\\r\n#") {
		return fmt.Errorf("%w: invalid outbound path", ErrInvalidRequest)
	}
	parsedPath, err := url.ParseRequestURI(r.Path)
	if err != nil || parsedPath.IsAbs() || parsedPath.Host != "" || parsedPath.Fragment != "" {
		return fmt.Errorf("%w: invalid outbound path", ErrInvalidRequest)
	}
	decodedPath, err := url.PathUnescape(parsedPath.EscapedPath())
	if err != nil || strings.ContainsAny(decodedPath, "\\\x00\r\n") {
		return fmt.Errorf("%w: invalid outbound path", ErrInvalidRequest)
	}
	for _, segment := range strings.Split(decodedPath, "/") {
		if segment == "." || segment == ".." {
			return fmt.Errorf("%w: invalid outbound path", ErrInvalidRequest)
		}
	}
	if len(r.Body) > MaxOutboundBodyBytes || (len(r.Body) != 0 && !json.Valid(r.Body)) {
		return fmt.Errorf("%w: invalid outbound body", ErrInvalidRequest)
	}
	return nil
}

func (r OutboundResponse) Validate() error {
	if r.ID == 0 || r.ID > MaxOutboundCalls || r.Status < 100 || r.Status > 599 || len(r.Body) > MaxOutboundBodyBytes {
		return fmt.Errorf("%w: invalid outbound response", ErrInvalidResult)
	}
	if len(r.Headers) > MaxOutboundHeaderCount {
		return fmt.Errorf("%w: too many outbound response headers", ErrInvalidResult)
	}
	bytes := 0
	seen := make(map[string]struct{}, len(r.Headers))
	for name, value := range r.Headers {
		lowerName := strings.ToLower(name)
		if name != lowerName || !safeOutboundHeader(name) || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("%w: unsafe outbound response header", ErrInvalidResult)
		}
		if _, exists := seen[lowerName]; exists {
			return fmt.Errorf("%w: duplicate outbound response header", ErrInvalidResult)
		}
		seen[lowerName] = struct{}{}
		for i := range len(value) {
			if value[i] < 0x20 || value[i] > 0x7e {
				return fmt.Errorf("%w: unsafe outbound response header", ErrInvalidResult)
			}
		}
		bytes += len(name) + len(value)
	}
	if bytes > MaxOutboundHeaderBytes {
		return fmt.Errorf("%w: outbound response headers too large", ErrInvalidResult)
	}
	return nil
}

func safeOutboundHeader(name string) bool {
	switch strings.ToLower(name) {
	case "content-type", "cache-control", "etag", "last-modified", "retry-after", "x-request-id":
		return true
	default:
		return false
	}
}

// RequestFromResolvedExecution is the narrow mapping used by vmmd adapters.
// The scheduler should pass the remaining host deadline as TimeoutMS when the
// request is built; this helper uses the admitted limit as the initial value
// and copies input so the persisted payload can be released independently.
func RequestFromResolvedExecution(id string, req api.ResolvedExecutionRequest) Request {
	input := append(json.RawMessage(nil), req.Input...)
	networkMode := req.Network.Mode
	if networkMode == "" {
		networkMode = api.ExecutionNetworkNone
	}
	version := Version
	if len(req.OutputFiles) != 0 {
		version = ArtifactVersion
	}
	profile := req.Profile
	if profile.Normalized() == api.ExecutionProfileStandard {
		profile = ""
	} else {
		version = ProfileVersion
	}
	if len(req.StoredInputs)+len(req.StoredOutputs) > 0 {
		version = FileVersion
	}
	if req.EnvironmentID != "" || req.Limits.Class == api.ExecutionClassExtended {
		version = ClassVersion
	}
	return Request{
		EnvironmentID: req.EnvironmentID,
		Class:         req.Limits.Class,
		InputFiles:    descriptors(req.StoredInputs), StoredOutputs: descriptors(req.StoredOutputs), MaxArtifactBytes: req.Limits.MaxArtifactBytes,
		Profile:     profile,
		Version:     version,
		ExecutionID: id,
		Runtime:     req.Runtime,
		Source:      req.Source,
		Entrypoint:  req.Entrypoint,
		Files:       cloneExecutionFiles(req.Files),
		OutputFiles: append([]string(nil), req.OutputFiles...),
		Input:       input,
		TimeoutMS:   req.Limits.TimeoutMS,
		MaxOutput:   req.Limits.MaxOutputBytes,
		NetworkMode: networkMode,
	}
}

// ErrorFrame is reserved for transport/protocol failures. A language error
// is a normal Result with status=failed; this frame never carries arbitrary
// guest output or host paths.
type ErrorFrame struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Validate enforces the same closed runtime/network and hard byte boundaries
// as admission. Plan-specific limits are checked before this package is
// called; these checks defend the guest boundary if a future caller bypasses
// apid or a stale scheduler sends malformed state.
func (r Request) Validate() error {
	if err := r.validateFiles(); err != nil {
		return err
	}
	if r.EnvironmentID != "" && (r.Version < ClassVersion || !runenv.ValidID(r.EnvironmentID) || r.Profile.Normalized() != api.ExecutionProfileStandard) {
		return ErrInvalidRequest
	}
	if r.Version != Version && r.Version != ArtifactVersion && r.Version != ProfileVersion && r.Version != FileVersion && r.Version != ClassVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrInvalidRequest, r.Version)
	}
	if len(r.OutputFiles) != 0 && r.Version < ArtifactVersion {
		return fmt.Errorf("%w: artifacts require version 2", ErrInvalidRequest)
	}
	if err := r.Profile.Validate(r.Runtime); err != nil || (r.Profile.Normalized() != api.ExecutionProfileStandard && r.Version < ProfileVersion) {
		return fmt.Errorf("%w: profile requires compatible runtime and protocol v3", ErrInvalidRequest)
	}
	if err := api.ValidateExecutionOutputFiles(r.OutputFiles); err != nil {
		return fmt.Errorf("%w: invalid output files", ErrInvalidRequest)
	}
	if strings.TrimSpace(r.ExecutionID) == "" || len(r.ExecutionID) > MaxExecutionIDBytes {
		return fmt.Errorf("%w: execution_id is empty or too long", ErrInvalidRequest)
	}
	if !r.Runtime.Valid() {
		return fmt.Errorf("%w: unsupported runtime %q", ErrInvalidRequest, r.Runtime)
	}
	if strings.TrimSpace(r.Source) != "" {
		if strings.ContainsRune(r.Source, '\x00') || len(r.Source) > api.ExecutionPlaintextFieldMaxBytes || len(r.Files) != 0 || r.Entrypoint != "" {
			return fmt.Errorf("%w: source is invalid or mixed with a bundle", ErrInvalidRequest)
		}
	} else if err := api.ValidateExecutionBundle(r.Entrypoint, r.Files, api.ExecutionPlaintextFieldMaxBytes); err != nil {
		return fmt.Errorf("%w: bundle is invalid: %w", ErrInvalidRequest, err)
	}
	if len(r.Input) == 0 {
		return fmt.Errorf("%w: input is empty", ErrInvalidRequest)
	}
	if len(r.Input) > api.ExecutionPlaintextFieldMaxBytes || !json.Valid(r.Input) {
		return fmt.Errorf("%w: input is invalid or too large", ErrInvalidRequest)
	}
	if !r.Class.ValidTimeout(r.TimeoutMS) || r.Class == api.ExecutionClassExtended && r.Version < ClassVersion {
		return fmt.Errorf("%w: timeout_ms is outside the hard range", ErrInvalidRequest)
	}
	if r.MaxOutput < api.ExecutionOutputMinBytes || r.MaxOutput > api.ExecutionOutputHardMaxBytes {
		return fmt.Errorf("%w: max_output_bytes is outside the hard range", ErrInvalidRequest)
	}
	if r.NetworkMode != api.ExecutionNetworkNone && r.NetworkMode != api.ExecutionNetworkAllowlist {
		return fmt.Errorf("%w: network mode %q is not supported", ErrInvalidRequest, r.NetworkMode)
	}
	return nil
}

func cloneExecutionFiles(files []api.ExecutionFile) []api.ExecutionFile {
	cloned := make([]api.ExecutionFile, len(files))
	for i, file := range files {
		cloned[i] = api.ExecutionFile{Path: file.Path, Content: append([]byte(nil), file.Content...)}
	}
	return cloned
}

// Validate validates the terminal result and the combined output budget.
func (r Result) Validate(maxOutput int) error {
	if !r.Status.Terminal() {
		return fmt.Errorf("%w: non-terminal status %q", ErrInvalidResult, r.Status)
	}
	if len(r.Result) == 0 {
		return fmt.Errorf("%w: result is empty", ErrInvalidResult)
	}
	if !json.Valid(r.Result) {
		return fmt.Errorf("%w: result is not valid JSON", ErrInvalidResult)
	}
	if r.FailureCode != "" && len(r.FailureCode) > MaxFailureMessageBytes {
		return fmt.Errorf("%w: failure code too long", ErrInvalidResult)
	}
	if len(r.FailureMessage) > MaxFailureMessageBytes {
		return fmt.Errorf("%w: failure message too long", ErrInvalidResult)
	}
	if err := api.ValidateExecutionArtifacts(r.Artifacts); err != nil {
		return fmt.Errorf("%w: invalid artifacts", ErrInvalidResult)
	}
	if r.Status != api.ExecutionStatusSucceeded && len(r.Artifacts) != 0 {
		return fmt.Errorf("%w: failed execution has artifacts", ErrInvalidResult)
	}
	if maxOutput < 0 || len(r.Result)+len(r.Stdout)+len(r.Stderr)+api.ExecutionArtifactsOutputBytes(r.Artifacts) > maxOutput {
		return fmt.Errorf("%w: combined output exceeds limit", ErrOutputLimitExceeded)
	}
	return nil
}

// Client speaks one request/response exchange over a connected Firecracker
// vsock stream. It is intentionally single-use: a restored VM must never be
// reused for a second caller.
type Client struct {
	conn net.Conn
	mu   sync.Mutex
	used bool
}

func NewClient(conn net.Conn) (*Client, error) {
	if conn == nil {
		return nil, fmt.Errorf("%w: nil connection", ErrInvalidRequest)
	}
	return &Client{conn: conn}, nil
}

// Execute sends exactly one request and drains frames until one terminal
// result arrives. Cancellation closes the stream so a stuck guest cannot keep
// the host goroutine or VM alive beyond the caller's deadline.
func (c *Client) Execute(ctx context.Context, req Request) (Result, error) {
	return c.ExecuteWithOutput(ctx, req, nil)
}

// ExecuteWithOutput is Execute with an optional callback for live stdout and
// stderr frames. The callback is invoked after the frame has passed the
// combined output-budget check and before the next frame is read. A callback
// error aborts the exchange; this is the backpressure and cancellation seam
// used by vmmd's server-streaming execution RPC.
func (c *Client) ExecuteWithOutput(ctx context.Context, req Request, receive OutputReceiver) (Result, error) {
	return c.ExecuteWithOutputAndBroker(ctx, req, receive, nil)
}

// ExecuteWithOutputAndBroker is the host-broker variant of Execute. The
// reader keeps draining stdout/stderr while an outbound call is in flight, so
// a guest writing output concurrently with a provider request cannot block
// the broker response behind a full vsock send buffer.
func (c *Client) ExecuteWithOutputAndBroker(ctx context.Context, req Request, receive OutputReceiver, broker OutboundCallFunc) (Result, error) {
	var zero Result
	if c == nil || c.conn == nil {
		return zero, fmt.Errorf("%w: nil client", ErrInvalidRequest)
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return zero, fmt.Errorf("%w: marshal request: %w", ErrInvalidRequest, err)
	}
	if len(body) > MaxRequestBytes {
		return zero, fmt.Errorf("%w: request body is %d bytes", ErrFrameTooLarge, len(body))
	}

	c.mu.Lock()
	if c.used {
		c.mu.Unlock()
		return zero, ErrAlreadyUsed
	}
	c.used = true
	c.mu.Unlock()

	stop := closeOnCancel(ctx, c.conn)
	defer stop()
	if err := writeFrame(ctx, c.conn, FrameRequest, body); err != nil {
		return zero, err
	}

	if err := c.sendInputs(ctx, req); err != nil {
		return zero, err
	}
	transfers := &outputTransfer{req: req}
	defer transfers.close()
	var out Result
	var brokerMu sync.Mutex
	var writeMu sync.Mutex
	seenCalls := make(map[uint64]struct{})
	var brokerBytes int
	var inFlight int
	var brokerErr error
	setBrokerErr := func(err error) {
		brokerMu.Lock()
		if brokerErr == nil {
			brokerErr = err
		}
		brokerMu.Unlock()
		_ = c.conn.Close()
	}
	for {
		frameType, frameBody, err := readFrame(ctx, c.conn)
		if err != nil {
			brokerMu.Lock()
			callErr := brokerErr
			brokerMu.Unlock()
			if callErr != nil {
				return zero, callErr
			}
			return zero, err
		}
		switch frameType {
		case FrameOutputStart, FrameOutputChunk, FrameOutputEnd:
			if err := transfers.frame(ctx, frameType, frameBody); err != nil {
				return zero, err
			}
		case FrameStdout:
			if len(out.Stdout)+len(out.Stderr)+len(frameBody) > req.MaxOutput {
				return zero, ErrOutputLimitExceeded
			}
			out.Stdout = append(out.Stdout, frameBody...)
			if receive != nil {
				if err := receive(ctx, "stdout", frameBody); err != nil {
					return zero, err
				}
			}
		case FrameStderr:
			if len(out.Stdout)+len(out.Stderr)+len(frameBody) > req.MaxOutput {
				return zero, ErrOutputLimitExceeded
			}
			out.Stderr = append(out.Stderr, frameBody...)
			if receive != nil {
				if err := receive(ctx, "stderr", frameBody); err != nil {
					return zero, err
				}
			}
		case FrameOutboundCall:
			if broker == nil {
				return zero, fmt.Errorf("%w: outbound call without a configured broker", ErrUnexpectedFrame)
			}
			var call OutboundRequest
			if err := json.Unmarshal(frameBody, &call); err != nil || call.Validate() != nil {
				return zero, fmt.Errorf("%w: malformed outbound call", ErrUnexpectedFrame)
			}
			brokerMu.Lock()
			_, duplicate := seenCalls[call.ID]
			frameBytes := len(frameBody) + frameHeaderBytes
			if duplicate || len(seenCalls) >= MaxOutboundCalls || brokerBytes+frameBytes > MaxOutboundTotalBytes {
				brokerMu.Unlock()
				return zero, ErrOutboundLimitExceeded
			}
			seenCalls[call.ID] = struct{}{}
			brokerBytes += frameBytes
			inFlight++
			brokerMu.Unlock()
			go func(call OutboundRequest) {
				response, callErr := broker(ctx, call)
				if callErr != nil {
					setBrokerErr(callErr)
					return
				}
				if response.ID == 0 {
					response.ID = call.ID
				}
				if response.ID != call.ID || response.Validate() != nil {
					setBrokerErr(fmt.Errorf("%w: invalid broker response", ErrInvalidResult))
					return
				}
				encoded, encodeErr := json.Marshal(response)
				if encodeErr != nil || len(encoded)+frameHeaderBytes > MaxOutboundTotalBytes {
					setBrokerErr(ErrOutboundLimitExceeded)
					return
				}
				brokerMu.Lock()
				if brokerBytes+len(encoded)+frameHeaderBytes > MaxOutboundTotalBytes {
					brokerMu.Unlock()
					setBrokerErr(ErrOutboundLimitExceeded)
					return
				}
				brokerBytes += len(encoded) + frameHeaderBytes
				brokerMu.Unlock()
				// The guest cannot produce its terminal result until the entire
				// response frame has been read. Decrement immediately before the
				// write so net.Pipe and fast vsock readers cannot race the host's
				// post-write bookkeeping against that terminal frame.
				brokerMu.Lock()
				inFlight--
				brokerMu.Unlock()
				writeMu.Lock()
				writeErr := writeFrame(ctx, c.conn, FrameOutboundResponse, encoded)
				writeMu.Unlock()
				if writeErr != nil {
					setBrokerErr(writeErr)
				}
			}(call)
		case FrameResult:
			brokerMu.Lock()
			pendingCalls := inFlight
			brokerMu.Unlock()
			if pendingCalls != 0 {
				return zero, fmt.Errorf("%w: terminal result arrived with broker calls in flight", ErrUnexpectedFrame)
			}
			if err := json.Unmarshal(frameBody, &out); err != nil {
				return zero, fmt.Errorf("%w: decode result: %w", ErrInvalidResult, err)
			}
			if err := out.Validate(req.MaxOutput); err != nil {
				return zero, err
			}
			if out.Status == api.ExecutionStatusSucceeded && !api.ExecutionArtifactsMatch(req.OutputFiles, out.Artifacts) {
				return zero, fmt.Errorf("%w: artifact selection mismatch", ErrInvalidResult)
			}
			if err := transfers.validate(out); err != nil {
				return zero, err
			}
			return out, nil
		case FrameError:
			var guestErr ErrorFrame
			if err := json.Unmarshal(frameBody, &guestErr); err != nil {
				return zero, fmt.Errorf("%w: decode error frame: %w", ErrUnexpectedFrame, err)
			}
			if guestErr.Code == "" || len(guestErr.Code) > MaxFailureMessageBytes || len(guestErr.Message) > MaxFailureMessageBytes {
				return zero, fmt.Errorf("%w: malformed error frame", ErrUnexpectedFrame)
			}
			return zero, fmt.Errorf("%w: %s", ErrGuestExecutionFailed, guestErr.Code)
		default:
			return zero, fmt.Errorf("%w: frame type %d", ErrUnexpectedFrame, frameType)
		}
	}
}

// OutputWriter streams one channel while enforcing the request's combined
// output budget. It is safe for a handler to use stdout and stderr
// concurrently; frame writes remain ordered by the connection mutex.
type OutputWriter struct {
	conn      net.Conn
	max       int
	mu        *sync.Mutex
	used      *int
	usedMu    *sync.Mutex
	ctx       context.Context
	frameType uint32
}

func (w *OutputWriter) Write(p []byte) (int, error) {
	if w == nil || w.conn == nil || w.mu == nil || w.used == nil || w.usedMu == nil {
		return 0, errors.New("execution protocol: nil output writer")
	}
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	written := 0
	for len(p) > 0 {
		n := len(p)
		if n > streamChunkBytes {
			n = streamChunkBytes
		}
		w.usedMu.Lock()
		if *w.used+n > w.max {
			w.usedMu.Unlock()
			return written, ErrOutputLimitExceeded
		}
		*w.used += n
		w.usedMu.Unlock()

		w.mu.Lock()
		err := writeFrame(w.ctx, w.conn, w.frameType, p[:n])
		w.mu.Unlock()
		if err != nil {
			w.usedMu.Lock()
			*w.used -= n
			w.usedMu.Unlock()
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// Handler executes one request. It must not retain source/input after return.
// A handler returning a Result with an empty result is normalized to JSON null
// by Serve; other validation failures become a bounded ErrorFrame.
type Handler func(context.Context, Request, *OutputWriter, *OutputWriter) (Result, error)

// HandlerWithBroker adds the narrowly-scoped Runs outbound capability while
// preserving Handler for guests and tests that have no broker support.
type HandlerWithBroker func(context.Context, Request, *OutputWriter, *OutputWriter, OutboundBroker) (Result, error)

// Serve handles one request on conn and then returns. The caller owns conn
// closure. The guest side should terminate its init process after Serve
// returns, ensuring the VM cannot become a reusable worker.
func Serve(ctx context.Context, conn net.Conn, handler Handler) error {
	if conn == nil || handler == nil {
		return fmt.Errorf("%w: nil connection or handler", ErrInvalidRequest)
	}
	return ServeWithBroker(ctx, conn, func(ctx context.Context, req Request, stdout, stderr *OutputWriter, _ OutboundBroker) (Result, error) {
		return handler(ctx, req, stdout, stderr)
	})
}

// ServeWithBroker handles one request and gives the trusted guest handler a
// sequential call/response channel. The broker contains no identity material;
// only vmmd and the scheduler see the signed assertion used upstream.
func ServeWithBroker(ctx context.Context, conn net.Conn, handler HandlerWithBroker) error {
	if conn == nil || handler == nil {
		return fmt.Errorf("%w: nil connection or handler", ErrInvalidRequest)
	}
	stop := closeOnCancel(ctx, conn)
	defer stop()
	frameType, body, err := readFrame(ctx, conn)
	if err != nil {
		return err
	}
	if frameType != FrameRequest {
		return writeError(ctx, conn, "unexpected_frame", "request frame required")
	}
	if len(body) > MaxRequestBytes {
		return writeError(ctx, conn, "invalid_request", "request body is too large")
	}
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		return writeError(ctx, conn, "invalid_request", "request is not valid JSON")
	}
	if err := req.Validate(); err != nil {
		return writeError(ctx, conn, "invalid_request", "request failed validation")
	}

	var streamMu sync.Mutex
	var usedMu sync.Mutex
	used := 0
	outCtx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutMS)*time.Millisecond)
	defer cancel()
	stdout := &OutputWriter{conn: conn, max: req.MaxOutput, mu: &streamMu, used: &used, usedMu: &usedMu, ctx: outCtx, frameType: FrameStdout}
	stderr := &OutputWriter{conn: conn, max: req.MaxOutput, mu: &streamMu, used: &used, usedMu: &usedMu, ctx: outCtx, frameType: FrameStderr}
	req.GuestFiles = guestFiles(outCtx, conn, req, &streamMu)
	broker := &guestOutboundBroker{conn: conn, ctx: outCtx, writeMu: &streamMu}
	result, handlerErr := handler(outCtx, req, stdout, stderr, broker)
	if handlerErr != nil {
		result = Result{Status: statusForHandlerError(outCtx, handlerErr), Result: json.RawMessage("null"), FailureCode: failureCodeForHandlerError(outCtx, handlerErr)}
	}
	if len(result.Result) == 0 {
		result.Result = json.RawMessage("null")
	}
	result.Stdout = nil
	result.Stderr = nil
	usedMu.Lock()
	streamBytes := used
	usedMu.Unlock()
	if err := result.Validate(req.MaxOutput - streamBytes); err != nil {
		return writeError(ctx, conn, "invalid_result", "result exceeded the output budget")
	}
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > MaxFrameBytes {
		return writeError(ctx, conn, "invalid_result", "result could not be encoded")
	}
	streamMu.Lock()
	err = writeFrame(ctx, conn, FrameResult, encoded)
	streamMu.Unlock()
	return err
}

type guestOutboundBroker struct {
	conn    net.Conn
	ctx     context.Context
	writeMu *sync.Mutex
	callMu  sync.Mutex
	nextID  uint64
	used    int
}

func (b *guestOutboundBroker) Call(ctx context.Context, request OutboundRequest) (OutboundResponse, error) {
	var zero OutboundResponse
	if b == nil || b.conn == nil || b.writeMu == nil {
		return zero, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := b.ctx.Err(); err != nil {
		return zero, err
	}
	b.callMu.Lock()
	defer b.callMu.Unlock()
	if b.nextID >= MaxOutboundCalls {
		return zero, ErrOutboundLimitExceeded
	}
	b.nextID++
	request.ID = b.nextID
	if err := request.Validate(); err != nil {
		return zero, err
	}
	encoded, err := json.Marshal(request)
	if err != nil || len(encoded)+frameHeaderBytes > MaxOutboundTotalBytes {
		return zero, ErrOutboundLimitExceeded
	}
	if b.used+len(encoded)+frameHeaderBytes > MaxOutboundTotalBytes {
		return zero, ErrOutboundLimitExceeded
	}
	b.used += len(encoded) + frameHeaderBytes
	b.writeMu.Lock()
	err = writeFrame(ctx, b.conn, FrameOutboundCall, encoded)
	b.writeMu.Unlock()
	if err != nil {
		return zero, err
	}
	frameType, body, err := readFrame(ctx, b.conn)
	if err != nil {
		return zero, err
	}
	if frameType != FrameOutboundResponse {
		return zero, fmt.Errorf("%w: expected outbound response frame", ErrUnexpectedFrame)
	}
	if len(body)+frameHeaderBytes+b.used > MaxOutboundTotalBytes {
		return zero, ErrOutboundLimitExceeded
	}
	b.used += len(body) + frameHeaderBytes
	var response OutboundResponse
	if err := json.Unmarshal(body, &response); err != nil || response.Validate() != nil || response.ID != request.ID {
		return zero, fmt.Errorf("%w: malformed outbound response", ErrUnexpectedFrame)
	}
	return response, nil
}

func statusForHandlerError(ctx context.Context, err error) api.ExecutionStatus {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return api.ExecutionStatusTimedOut
	}
	return api.ExecutionStatusFailed
}

func failureCodeForHandlerError(ctx context.Context, err error) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, ErrOutputLimitExceeded) {
		return "output_limit"
	}
	return "guest_error"
}

func writeError(ctx context.Context, conn net.Conn, code, message string) error {
	if len(code) > MaxFailureMessageBytes || len(message) > MaxFailureMessageBytes {
		return ErrInvalidResult
	}
	body, err := json.Marshal(ErrorFrame{Code: code, Message: message})
	if err != nil {
		return err
	}
	return writeFrame(ctx, conn, FrameError, body)
}

func writeFrame(ctx context.Context, conn net.Conn, frameType uint32, body []byte) error {
	if len(body) > MaxFrameBytes {
		return ErrFrameTooLarge
	}
	var hdr [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(hdr[0:4], frameType)
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(body)))
	if err := connDeadline(ctx, conn); err != nil {
		return err
	}
	if err := writeAll(conn, hdr[:]); err != nil {
		return contextError(ctx, err)
	}
	if len(body) != 0 {
		if err := writeAll(conn, body); err != nil {
			return contextError(ctx, err)
		}
	}
	return nil
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(p) {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func readFrame(ctx context.Context, conn net.Conn) (uint32, []byte, error) {
	var zero uint32
	var hdr [frameHeaderBytes]byte
	if err := connDeadline(ctx, conn); err != nil {
		return zero, nil, err
	}
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return zero, nil, contextError(ctx, err)
	}
	frameType := binary.BigEndian.Uint32(hdr[0:4])
	bodyLen := binary.BigEndian.Uint32(hdr[4:8])
	if bodyLen > MaxFrameBytes {
		return zero, nil, fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, bodyLen)
	}
	if frameType >= FrameInputChunk && frameType <= FrameOutputEnd && bodyLen > api.ExecutionFileStreamChunkBytes+4 {
		return zero, nil, ErrFrameTooLarge
	}
	body := make([]byte, int(bodyLen))
	if _, err := io.ReadFull(conn, body); err != nil {
		return zero, nil, contextError(ctx, err)
	}
	return frameType, body, nil
}

func connDeadline(ctx context.Context, conn net.Conn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
		return nil
	}
	return conn.SetDeadline(time.Time{})
}

func contextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	// A connection deadline and a context deadline can fire in adjacent
	// scheduler ticks. net.Pipe and Unix sockets commonly report the former as
	// a timeout just before ctx.Err observes the latter; preserve the protocol
	// contract by mapping that race back to context.DeadlineExceeded.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return context.DeadlineExceeded
		}
	}
	return err
}

// closeOnCancel closes conn when ctx is cancelled before the returned stop
// runs. stop waits for the watcher to exit: if it only signalled, a watcher
// not yet scheduled would find both its cases ready once the caller then
// cancelled ctx, and select's random choice closed the connection after a
// normal return about half the time (TestInteractiveLeavesConnectionOpenAfterResult
// caught it in CI).
func closeOnCancel(ctx context.Context, conn net.Conn) func() {
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}
