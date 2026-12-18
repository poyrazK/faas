package sandboxdata

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func eventQuery(raw string) (api.SandboxEventQuery, *api.Problem) {
	var q api.SandboxEventQuery
	values, err := url.ParseQuery(raw)
	if err != nil {
		return q, api.ErrValidation("invalid sandbox event query")
	}
	for k, v := range values {
		if len(v) != 1 || v[0] == "" {
			return q, api.ErrValidation("provide each sandbox event option once with a value")
		}
		switch k {
		case "service":
			q.Service = v[0]
		case "handle":
			q.Handle = v[0]
		case "type":
			q.Type = v[0]
		case "after":
			q.After, err = strconv.ParseInt(v[0], 10, 64)
		case "wait_ms":
			q.WaitMillis, err = strconv.ParseInt(v[0], 10, 64)
		case "limit":
			q.Limit, err = strconv.Atoi(v[0])
			if q.Limit == 0 {
				return q, api.ErrValidation("limit must be between 1 and 64")
			}
		default:
			return q, api.ErrValidation("unknown sandbox event option")
		}
		if err != nil {
			return q, api.ErrValidation(k + " must be an integer")
		}
	}
	return q, q.Validate()
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.ContentLength != 0 {
		api.WriteProblem(w, api.ErrValidation("sandbox events take no request body"))
		return
	}
	q, prob := eventQuery(r.URL.RawQuery)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpEvents, Events: &q}, nil, nil)
	if unsupportedGuestOperation(prob) {
		prob = api.ErrSandboxUnsupported("sandbox events", "start a session with an updated image to read sandbox events")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	page, err := api.DecodeSandboxEvents(raw, q)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, api.CodeInternal, "Sandbox failed", err.Error()))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, page)
}
