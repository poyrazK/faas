package sandboxdata

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func (h *Handler) stack(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.claims(w, r)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		mutation := op == sandboxproto.OpStackUp || op == sandboxproto.OpStackRetry
		if (op != sandboxproto.OpStackWait && r.URL.RawQuery != "") || (!mutation && r.ContentLength != 0) {
			api.WriteProblem(w, api.ErrValidation("unexpected stack query or body"))
			return
		}
		req := sandboxproto.Request{Op: op}
		var body json.RawMessage
		if mutation {
			if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
				return
			}
			req.TimeoutMillis, req.MaxOutputBytes = c.ExecTimeoutMaxMillis, c.ExecOutputMaxBytes
		}
		switch op {
		case sandboxproto.OpStackWait:
			req.WaitMillis = api.SandboxStackMaxWaitMillis
			if r.URL.RawQuery != "" {
				q, err := url.ParseQuery(r.URL.RawQuery)
				ms, parseErr := strconv.ParseInt(q.Get("wait_ms"), 10, 64)
				if err != nil || parseErr != nil || len(q) != 1 || len(q["wait_ms"]) != 1 {
					api.WriteProblem(w, api.ErrValidation("expected a single wait_ms integer"))
					return
				}
				req.WaitMillis = ms
			}
		case sandboxproto.OpStackRetry:
			var retry api.SandboxStackRetryRequest
			if !utf8.Valid(body) || sandboxproto.DecodeStrict(body, &retry) != nil {
				api.WriteProblem(w, api.ErrValidation("invalid stack retry request"))
				return
			}
			req.StackRetry = &retry
		case sandboxproto.OpStackUp:
			var stack api.SandboxStackRequest
			if !utf8.Valid(body) || sandboxproto.DecodeStrict(body, &stack) != nil {
				api.WriteProblem(w, api.ErrValidation("invalid stack definition, use an argument array for each cmd"))
				return
			}
			for _, d := range stack.Services {
				if d.TimeoutMillis > c.ExecTimeoutMaxMillis {
					api.WriteProblem(w, limitProblem("timeout_ms", c.ExecTimeoutMaxMillis, d.TimeoutMillis))
					return
				}
				if d.MaxOutputBytes > c.ExecOutputMaxBytes {
					api.WriteProblem(w, limitProblem("max_output_bytes", c.ExecOutputMaxBytes, d.MaxOutputBytes))
					return
				}
			}
			req.Stack = &stack
		}
		raw, prob := h.call(r.Context(), c, req, nil, nil)
		if unsupportedGuestOperation(prob) {
			prob = api.ErrSandboxUnsupported("service stacks", "start a session with an updated image to use service stacks")
		}
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		status, err := api.DecodeSandboxStackResult(raw, req.StackWaitMillis() > 0)
		if err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", err.Error()))
			return
		}
		httpkit.WriteJSON(w, http.StatusOK, status)
	}
}
