package agenttraces

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Ingest handles POST /v1/agent-traces/v1/traces, an OTLP/HTTP trace export in
// protobuf or JSON.
func (h *Handler) Ingest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	limits := planLimits(acct.Plan)
	if limits.Spans == 0 {
		api.WriteProblem(w, api.ErrAgentTraceQuota(acct.Plan, 0, 0, time.Time{}))
		return
	}
	uploads, leave := h.exports.enter(acct.ID)
	if leave == nil {
		busy(w)
		return
	}
	defer leave()
	body, jsonBody, prob := readExport(w, r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	done := h.exports.start(r.Context(), uploads)
	if done == nil {
		busy(w)
		return
	}
	defer done()
	h.keep(w, r, acct, limits, body, jsonBody)
}

func busy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.ErrCapacity("too many trace exports at once; the exporter sends this one again"))
}

// keep stores an uploaded export and answers.
func (h *Handler) keep(w http.ResponseWriter, r *http.Request, acct state.Account, limits agentstore.ExternalTraceLimits, body []byte, jsonBody bool) {
	req, prob := decode(body, jsonBody)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	account, err := h.Store.ExternalTraceAccount(r.Context(), acct.ID)
	if err != nil {
		h.failed(w, r, "read trace account", err)
		return
	}
	spans, invalid := intake.Read(req, account.RecordContent, h.now())
	if len(spans) > api.AgentTraceExportSpansMax {
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation, "Export too large",
			fmt.Sprintf("an export has at most %d spans; lower the exporter's batch size", api.AgentTraceExportSpansMax)).
			WithLimit(api.AgentTraceExportSpansMax, int64(len(spans))))
		return
	}
	var res agentstore.ExternalTraceResult
	if len(spans) > 0 {
		if res, err = h.Store.AddExternalSpans(r.Context(), acct.ID, spans, limits); err != nil {
			h.failed(w, r, "store trace spans", err)
			return
		}
	}
	if len(spans) > 0 && res.OverQuota == len(spans) {
		api.WriteProblem(w, api.ErrAgentTraceQuota(acct.Plan, limits.Spans, res.MonthSpans, monthEnd(h.now())))
		return
	}
	respond(w, rejected(acct.Plan, limits, invalid, res, monthEnd(h.now())), jsonBody)
}

// rejected says which spans were not kept, and why, or returns nil.
func rejected(plan api.Plan, limits agentstore.ExternalTraceLimits, invalid int, res agentstore.ExternalTraceResult, resets time.Time) *coltracepb.ExportTracePartialSuccess {
	var why []string
	if res.OverQuota > 0 {
		why = append(why, api.ErrAgentTraceQuota(plan, limits.Spans, res.MonthSpans, resets).Detail)
	}
	if res.OverTrace > 0 {
		why = append(why, fmt.Sprintf("a trace keeps %d spans", api.AgentTraceSpansMax))
	}
	if invalid > 0 {
		why = append(why, "a span needs a trace ID, a span ID and a start time")
	}
	n := int64(invalid + res.OverQuota + res.OverTrace)
	if res.ContentFull {
		why = append(why, fmt.Sprintf("the month's %d MB of recorded text are used, so steps are kept without it", limits.ContentBytes>>20))
	}
	if len(why) == 0 {
		return nil
	}
	return &coltracepb.ExportTracePartialSuccess{RejectedSpans: n, ErrorMessage: strings.Join(why, "; ")}
}

func respond(w http.ResponseWriter, partial *coltracepb.ExportTracePartialSuccess, jsonBody bool) {
	out := &coltracepb.ExportTraceServiceResponse{PartialSuccess: partial}
	contentType, marshal := "application/x-protobuf", proto.Marshal
	if jsonBody {
		contentType, marshal = "application/json", protojson.Marshal
	}
	body, err := marshal(out)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal(""))
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func readExport(w http.ResponseWriter, r *http.Request) ([]byte, bool, *api.Problem) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	jsonBody := mediaType == "application/json"
	if !jsonBody && mediaType != "application/x-protobuf" {
		return nil, false, api.NewProblem(http.StatusUnsupportedMediaType, api.CodeValidation, "Unsupported content type",
			"send OTLP traces over HTTP as application/x-protobuf or application/json")
	}
	body, prob := readBody(w, r)
	return body, jsonBody, prob
}

func decode(body []byte, jsonBody bool) (*coltracepb.ExportTraceServiceRequest, *api.Problem) {
	if jsonBody {
		var prob *api.Problem
		if body, prob = jsonToProto(body); prob != nil {
			return nil, prob
		}
	}
	req := &coltracepb.ExportTraceServiceRequest{}
	if err := proto.Unmarshal(body, req); err != nil {
		return nil, notAnExport()
	}
	return req, nil
}

func notAnExport() *api.Problem {
	return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid trace export", "the body is not a valid OTLP trace export")
}

// jsonToProto uses the Collector's codec, because OTLP/JSON writes trace and
// span IDs in hex where protobuf's own JSON expects base64.
func jsonToProto(body []byte) ([]byte, *api.Problem) {
	export := ptraceotlp.NewExportRequest()
	if err := export.UnmarshalJSON(body); err != nil {
		return nil, notAnExport()
	}
	out, err := export.MarshalProto()
	if err != nil {
		return nil, notAnExport()
	}
	return out, nil
}

// readBody reads an export of at most api.AgentTraceExportMaxBytes, both as
// sent and once decompressed.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *api.Problem) {
	tooLarge := api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation, "Export too large",
		fmt.Sprintf("a trace export may be at most %d bytes, compressed or not; lower the exporter's batch size", api.AgentTraceExportMaxBytes))
	var in io.Reader = http.MaxBytesReader(w, r.Body, api.AgentTraceExportMaxBytes)
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip":
		zr, err := gzip.NewReader(in)
		if err != nil {
			return nil, bodyProblem(err, tooLarge)
		}
		defer func() { _ = zr.Close() }()
		in = zr
	default:
		return nil, api.NewProblem(http.StatusUnsupportedMediaType, api.CodeValidation, "Unsupported content encoding", "send the export uncompressed or with gzip")
	}
	body, err := io.ReadAll(io.LimitReader(in, api.AgentTraceExportMaxBytes+1))
	if err != nil {
		return nil, bodyProblem(err, tooLarge)
	}
	if len(body) > api.AgentTraceExportMaxBytes {
		return nil, tooLarge
	}
	return body, nil
}

func bodyProblem(err error, tooLarge *api.Problem) *api.Problem {
	var maxBytes *http.MaxBytesError
	if errors.As(err, &maxBytes) {
		return tooLarge
	}
	return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid trace export", "the body could not be read")
}
