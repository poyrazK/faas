package sandboxdata

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

func (h *Handler) service(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.claims(w, r)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.RawQuery != "" || (op != sandboxproto.OpServiceStart && r.ContentLength != 0) {
			api.WriteProblem(w, api.ErrValidation("service actions take no query parameters and only PUT accepts a body"))
			return
		}
		name := r.PathValue("name")
		req := sandboxproto.Request{Op: op, ServiceName: name}
		switch op {
		case sandboxproto.OpServiceStart:
			var raw json.RawMessage
			if !httpkit.DecodeJSONLimit(w, r, &raw, requestMaxBytes) {
				return
			}
			var prob *api.Problem
			req, prob = serviceStartRequest(c, name, raw)
			if prob != nil {
				api.WriteProblem(w, prob)
				return
			}
		case sandboxproto.OpServiceRestart:
			req.TimeoutMillis, req.MaxOutputBytes = c.ExecTimeoutMaxMillis, c.ExecOutputMaxBytes
		}
		raw, prob := h.call(r.Context(), c, req, nil, nil)
		if unsupportedGuestOperation(prob) {
			prob = api.ErrSandboxUnsupported("named services", "start a session with an updated image to use named services")
		}
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		// Only relay the status receipt. Service definitions can contain
		// secrets, and even a malformed guest must not echo them here.
		var result any
		var err error
		if op == sandboxproto.OpServiceList {
			result, err = api.DecodeSandboxServiceList(raw)
		} else {
			result, err = api.DecodeSandboxService(raw, name)
		}
		if err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", err.Error()))
			return
		}
		httpkit.WriteJSON(w, http.StatusOK, result)
	}
}

func serviceStartRequest(c sandboxtoken.Claims, name string, raw json.RawMessage) (sandboxproto.Request, *api.Problem) {
	var body struct {
		Cmd            json.RawMessage                  `json:"cmd"`
		Workdir        string                           `json:"workdir,omitempty"`
		Env            map[string]string                `json:"env,omitempty"`
		TimeoutMillis  int64                            `json:"timeout_ms,omitempty"`
		MaxOutputBytes int64                            `json:"max_output_bytes,omitempty"`
		Limits         *api.SandboxCommandLimits        `json:"limits,omitempty"`
		Readiness      *api.SandboxCommandReadyRequest  `json:"readiness,omitempty"`
		HealthCheck    *api.SandboxServiceHealthCheck   `json:"health_check,omitempty"`
		RestartPolicy  *api.SandboxServiceRestartPolicy `json:"restart_policy,omitempty"`
		RestartOnEdit  []string                         `json:"restart_on_edit,omitempty"`
	}
	if !utf8.Valid(raw) || sandboxproto.DecodeStrict(raw, &body) != nil || body.TimeoutMillis < 0 || body.MaxOutputBytes < 0 {
		return sandboxproto.Request{}, api.ErrValidation("invalid sandbox service definition")
	}
	var line string
	if json.Unmarshal(body.Cmd, &line) == nil && strings.TrimSpace(line) == "" {
		return sandboxproto.Request{}, api.ErrValidation("cmd cannot be empty")
	}
	if body.TimeoutMillis == 0 {
		body.TimeoutMillis = c.ExecTimeoutMaxMillis
	}
	req, prob := execRequest(c, execBody{Cmd: body.Cmd, Background: true, Workdir: body.Workdir, Env: body.Env,
		TimeoutMillis: body.TimeoutMillis, MaxOutputBytes: body.MaxOutputBytes, Limits: body.Limits})
	if prob != nil {
		return req, prob
	}
	req.Op, req.ServiceName = sandboxproto.OpServiceStart, name
	req.RestartOnEdit = body.RestartOnEdit
	req.HealthCheck, req.RestartPolicy, prob = api.NormalizeSandboxServicePolicies(body.Readiness, body.HealthCheck, body.RestartPolicy, body.RestartOnEdit...)
	if prob != nil {
		return req, prob
	}
	if body.Readiness != nil {
		if body.Readiness.TimeoutMillis == 0 {
			body.Readiness.TimeoutMillis = min(req.TimeoutMillis, api.SandboxReadyDefaultTimeoutMillis)
		}
		check := body.Readiness.WithDefaults()
		req.Ready = &check
	}
	return req, nil
}
