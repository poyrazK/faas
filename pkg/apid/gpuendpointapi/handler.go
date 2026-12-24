// Package gpuendpointapi is apid's surface for GPU endpoints
// (ADR-20261224103256). It records what customers ask for; outboundd talks to
// providers.
package gpuendpointapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/state"
)

const maxBodyBytes = 1 << 20

// Handler serves /v1/gpu-endpoints.
type Handler struct {
	// Service is nil while no backend file is configured.
	Service *gpuendpoints.Service
	// BaseURL is outboundd's public address.
	BaseURL string
	Audit   func(ctx context.Context, kind string, accountID *string, data map[string]any)
}

func (h Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w) {
		return
	}
	endpoints, err := h.Service.List(r.Context(), acct.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	out := api.GPUEndpointsResponse{Endpoints: make([]api.GPUEndpoint, 0, len(endpoints)), Limit: api.MustLimitsFor(acct.Plan).GPUEndpointsMax}
	for _, endpoint := range endpoints {
		shown, err := h.show(r.Context(), endpoint)
		if err != nil {
			writeError(w, err)
			return
		}
		out.Endpoints = append(out.Endpoints, shown)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h Handler) Create(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var request api.CreateGPUEndpointRequest
	if !h.ready(w) || !httpkit.DecodeJSONLimit(w, r, &request, maxBodyBytes) {
		return
	}
	var secrets gpuendpoints.Secrets
	if request.Secrets != nil {
		secrets = secretsOf(*request.Secrets)
	}
	endpoint, err := h.Service.Create(r.Context(), acct.ID, request.Name, specOf(request.GPUEndpointSpec), secrets)
	if err != nil {
		writeError(w, err)
		return
	}
	h.Audit(r.Context(), "gpu_endpoint.created", &acct.ID, map[string]any{"endpoint_id": endpoint.ID, "name": endpoint.Name, "gpu_class": string(endpoint.Spec.GPUClass)})
	h.write(w, r, http.StatusAccepted, endpoint)
}

func (h Handler) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w) {
		return
	}
	endpoint, err := h.Service.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	h.write(w, r, http.StatusOK, endpoint)
}

func (h Handler) Update(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var request api.UpdateGPUEndpointRequest
	if !h.ready(w) || !httpkit.DecodeJSONLimit(w, r, &request, maxBodyBytes) {
		return
	}
	var secrets *gpuendpoints.Secrets
	if request.Secrets != nil {
		replacement := secretsOf(*request.Secrets)
		secrets = &replacement
	}
	endpoint, err := h.Service.Update(r.Context(), acct.ID, r.PathValue("id"), specOf(request.GPUEndpointSpec), secrets, request.Generation)
	if err != nil {
		writeError(w, err)
		return
	}
	h.Audit(r.Context(), "gpu_endpoint.updated", &acct.ID, map[string]any{"endpoint_id": endpoint.ID, "secrets_replaced": secrets != nil})
	h.write(w, r, http.StatusAccepted, endpoint)
}

func (h Handler) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w) {
		return
	}
	endpoint, err := h.Service.Delete(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	h.Audit(r.Context(), "gpu_endpoint.deleted", &acct.ID, map[string]any{"endpoint_id": endpoint.ID})
	h.write(w, r, http.StatusAccepted, endpoint)
}

func (h Handler) ListTokens(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w) {
		return
	}
	tokens, err := h.Service.ListTokens(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	out := api.GPUEndpointTokensResponse{Tokens: make([]api.GPUEndpointToken, 0, len(tokens))}
	for _, token := range tokens {
		out.Tokens = append(out.Tokens, api.GPUEndpointToken{Name: token.Name, CreatedAt: token.CreatedAt.Format(time.RFC3339)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h Handler) CreateToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var request api.CreateGPUEndpointTokenRequest
	if !h.ready(w) || !httpkit.DecodeJSONLimit(w, r, &request, maxBodyBytes) {
		return
	}
	id := r.PathValue("id")
	token, err := h.Service.CreateToken(r.Context(), acct.ID, id, request.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	h.Audit(r.Context(), "gpu_endpoint.token_created", &acct.ID, map[string]any{"endpoint_id": id, "name": request.Name})
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.GPUEndpointToken{Name: request.Name, Token: token})
}

func (h Handler) RevokeToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.ready(w) {
		return
	}
	id, name := r.PathValue("id"), r.PathValue("name")
	if err := h.Service.RevokeToken(r.Context(), acct.ID, id, name); err != nil {
		writeError(w, err)
		return
	}
	h.Audit(r.Context(), "gpu_endpoint.token_revoked", &acct.ID, map[string]any{"endpoint_id": id, "name": name})
	w.WriteHeader(http.StatusNoContent)
}

func (h Handler) ready(w http.ResponseWriter) bool {
	if h.Service == nil {
		writeError(w, gpuendpoints.ErrClosed)
		return false
	}
	return true
}

func (h Handler) write(w http.ResponseWriter, r *http.Request, status int, endpoint gpuendpoints.Endpoint) {
	shown, err := h.show(r.Context(), endpoint)
	if err != nil {
		writeError(w, err)
		return
	}
	httpkit.WriteJSON(w, status, shown)
}

func (h Handler) show(ctx context.Context, endpoint gpuendpoints.Endpoint) (api.GPUEndpoint, error) {
	spent, err := h.Service.SpendThisMonth(ctx, endpoint)
	if err != nil {
		return api.GPUEndpoint{}, err
	}
	spec := endpoint.Spec
	return api.GPUEndpoint{
		ID: endpoint.ID, Name: endpoint.Name, URL: strings.TrimSuffix(h.BaseURL, "/") + gpuendpoints.PathPrefix + endpoint.ID,
		GPUEndpointSpec: api.GPUEndpointSpec{
			Region: spec.Region, GPUClass: string(spec.GPUClass), Image: spec.Image, Port: spec.Port, HealthPath: spec.HealthPath,
			MaxWorkers: spec.MaxWorkers, IdleTimeoutSeconds: spec.IdleTimeoutSeconds, RequestTimeoutSeconds: spec.RequestTimeoutSeconds,
			MonthlySpendCapMillicents: spec.MonthlySpendCapMillicents,
		},
		State: string(endpoint.State), Suspended: string(endpoint.Suspended), LastErrorCode: endpoint.LastErrorCode,
		Generation: endpoint.DesiredGeneration, SecretNames: append([]string{}, endpoint.SecretNames...),
		PriceMillicentsPerGPUHour: gpuendpoints.CustomerRate(endpoint.ProviderRate), SpentThisMonthMillicents: min(spent, spec.MonthlySpendCapMillicents),
		UsageRecordedThrough: endpoint.UsageThrough.Format(time.RFC3339), CreatedAt: endpoint.CreatedAt.Format(time.RFC3339),
	}, nil
}

func specOf(spec api.GPUEndpointSpec) gpuendpoints.Spec {
	return gpuendpoints.Spec{
		Region: spec.Region, GPUClass: gpuendpoints.GPUClass(spec.GPUClass), Image: spec.Image, Port: spec.Port, HealthPath: spec.HealthPath,
		MaxWorkers: spec.MaxWorkers, IdleTimeoutSeconds: spec.IdleTimeoutSeconds, RequestTimeoutSeconds: spec.RequestTimeoutSeconds,
		MonthlySpendCapMillicents: spec.MonthlySpendCapMillicents,
	}
}

func secretsOf(secrets api.GPUEndpointSecrets) gpuendpoints.Secrets {
	out := gpuendpoints.Secrets{Env: secrets.Env}
	if secrets.Registry != nil {
		out.Registry = &gpuendpoints.RegistryAuth{Username: secrets.Registry.Username, Password: secrets.Registry.Password}
	}
	return out
}

func writeError(w http.ResponseWriter, err error) {
	problem := api.ErrCapacity("could not reach GPU endpoints")
	switch {
	case errors.Is(err, gpuendpoints.ErrInvalid):
		problem = api.ErrValidation(strings.TrimPrefix(err.Error(), gpuendpoints.ErrInvalid.Error()+": "))
	case errors.Is(err, gpuendpoints.ErrNotFound):
		problem = api.NewProblem(http.StatusNotFound, api.CodeNotFound, "GPU endpoint not found", "no such GPU endpoint or token")
	case errors.Is(err, gpuendpoints.ErrQuotaExceeded):
		problem = api.NewProblem(http.StatusForbidden, api.CodeGPUEndpoint, "GPU endpoint limit reached", "your plan's GPU endpoint limit is reached; GPU endpoints need the Pro or Scale plan")
	case errors.Is(err, gpuendpoints.ErrConflict):
		problem = api.NewProblem(http.StatusConflict, api.CodeConflict, "GPU endpoint conflict", "the name is used, or the endpoint changed since you read it")
	case errors.Is(err, gpuendpoints.ErrUnsupported):
		problem = api.NewProblem(http.StatusUnprocessableEntity, api.CodeGPUEndpoint, "Not available", "no GPU capacity offers this region, GPU class and size")
	case errors.Is(err, gpuendpoints.ErrClosed):
		problem = api.NewProblem(http.StatusServiceUnavailable, api.CodeGPUEndpoint, "GPU endpoints are not open", "new GPU endpoints cannot be created now")
	}
	api.WriteProblem(w, problem)
}
