package sandboxdata

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// fileRange uses the normal session-token and resume path. A bad query
// must fail before a sleeping session can be resumed.
func (h *Handler) fileRange(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	req, prob := fileRangeRequest(r.URL.RawQuery)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	raw, prob := h.call(r.Context(), c, req, nil, nil)
	if unsupportedGuestOperation(prob) {
		prob = api.ErrSandboxUnsupported("file ranges", "this session does not support range reads. Start a session with an updated image")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeResult(w, http.StatusOK, raw, prob)
}

// Older vmmd and guest decoders reject new fields before checking the
// operation name. Callers should report an unsupported operation.
func unsupportedGuestOperation(prob *api.Problem) bool {
	return prob != nil && prob.Code == api.CodeValidation && (strings.Contains(prob.Detail, "unknown op") ||
		prob.Detail == "the sandbox request is not valid JSON" || prob.Detail == "the request is not valid JSON")
}

func fileRangeRequest(raw string) (sandboxproto.Request, *api.Problem) {
	req := sandboxproto.Request{Op: sandboxproto.OpFileRange, MaxBytes: api.SandboxFileRangeMaxBytes}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return req, api.ErrValidation("invalid file range query")
	}
	for key, values := range q {
		if len(values) != 1 {
			return req, api.ErrValidation("each file range parameter must appear once")
		}
		switch key {
		case "path":
			req.Path = values[0]
		case "offset", "max_bytes":
			n, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil {
				return req, api.ErrValidation(key + " must be an integer")
			}
			if key == "offset" {
				req.Offset = n
			} else {
				req.MaxBytes = n
			}
		case "tail":
			if values[0] != "true" && values[0] != "false" {
				return req, api.ErrValidation("tail must be true or false")
			}
			req.Tail = values[0] == "true"
		default:
			return req, api.ErrValidation("file ranges accept only path, offset, max_bytes and tail")
		}
	}
	if req.Tail && q.Has("offset") {
		return req, api.ErrValidation("use either offset or tail=true")
	}
	return req, nil
}
