package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/gpuendpointapi"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/gpuendpoints/drivers"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

const gpuEndpointBillingInterval = time.Hour

// withGPUEndpoints gives apid the customer side of GPU endpoints
// (ADR-20261224103256): it records intent and seals values it cannot open.
// Without a backend file the routes answer that the feature is not open.
func (s *server) withGPUEndpoints(getenv func(string) string, pool *pgxpool.Pool) error {
	registry, err := gpuendpoints.LoadRegistry(getenv, drivers.All())
	if err != nil || registry == nil {
		return err
	}
	service, err := gpuendpoints.NewService(registry, gpuendpoints.NewStore(pool), gpuendpoints.Options{
		Policy: s.gpuEndpointPolicy, MaxEndpoints: s.gpuEndpointLimit, Seal: sealGPUEndpointSecrets, Logger: s.log,
	})
	if err != nil {
		return err
	}
	s.gpuEndpoints, s.gpuEndpointsURL = service, getenv("FAAS_GPU_ENDPOINTS_URL")
	return nil
}

// runGPUEndpointBilling sends owed charges to the billing provider. It is safe
// on several apid nodes: a charge's ID makes a second delivery a duplicate.
func (s *server) runGPUEndpointBilling(ctx context.Context) {
	sink, _ := s.billingProvider.(billing.GPUEndpointChargeSink)
	if s.gpuEndpoints == nil || sink == nil {
		return
	}
	ticker := time.NewTicker(gpuEndpointBillingInterval)
	defer ticker.Stop()
	for {
		if from, live := sink.GPUEndpointBillingFrom(); live {
			err := s.gpuEndpoints.Bill(ctx, from, func(ctx context.Context, step gpuendpoints.ChargeStep) error {
				return sink.PublishGPUEndpointCharge(ctx, billing.GPUEndpointCharge{ID: step.ID(), AccountID: step.AccountID, Month: step.Month, At: step.At,
					DeliveredMillicents: step.DeliveredMillicents, TargetMillicents: step.TargetMillicents})
			})
			if err != nil && ctx.Err() == nil {
				s.log.Warn("GPU endpoint charges not delivered; they are sent again", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) gpuEndpointPolicy() gpuendpoints.Policy {
	policy, err := gpuendpoints.ParsePolicy(s.runtimeConfig.Value(gpuendpoints.PolicyKey))
	if err != nil {
		return gpuendpoints.Policy{}
	}
	return policy
}

func (s *server) gpuEndpointLimit(ctx context.Context, accountID string) (int, error) {
	account, err := s.store.AccountByID(ctx, accountID)
	if err != nil {
		return 0, err
	}
	if account.Status != state.AccountActive {
		return 0, nil
	}
	return api.MustLimitsFor(account.Plan).GPUEndpointsMax, nil
}

// sealGPUEndpointSecrets seals to the outbound domain alone, so neither apid
// nor a compute node can read a customer's model tokens.
func sealGPUEndpointSecrets(_ context.Context, namespace string, plaintext []byte) ([]byte, error) {
	recipient := recipientOrNil(outboundDomainRecipient)
	if recipient == nil {
		return nil, errors.New("the outbound seal domain is not staged")
	}
	sealed, err := secretbox.SealBytes(recipient, namespace, plaintext, 2*gpuendpoints.MaxSecretBytes)
	if err != nil {
		return nil, fmt.Errorf("seal GPU endpoint values: %w", err)
	}
	return sealed, nil
}

func (s *server) registerGPUEndpointRoutes(mux *http.ServeMux) {
	handle := func(call func(gpuendpointapi.Handler) accountHandler) accountHandler {
		return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
			call(gpuendpointapi.Handler{Service: s.gpuEndpoints, BaseURL: s.gpuEndpointsURL, Audit: s.audit.Emit})(w, r, acct)
		}
	}
	read := func(call func(gpuendpointapi.Handler) accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(handle(call))))
	}
	write := func(call func(gpuendpointapi.Handler) accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopeAdmin)(handle(call))))
	}
	type handler = gpuendpointapi.Handler
	mux.HandleFunc("GET /v1/gpu-endpoints", read(func(h handler) accountHandler { return h.List }))
	mux.HandleFunc("POST /v1/gpu-endpoints", write(func(h handler) accountHandler { return h.Create }))
	mux.HandleFunc("GET /v1/gpu-endpoints/{id}", read(func(h handler) accountHandler { return h.Get }))
	mux.HandleFunc("PUT /v1/gpu-endpoints/{id}", write(func(h handler) accountHandler { return h.Update }))
	mux.HandleFunc("DELETE /v1/gpu-endpoints/{id}", write(func(h handler) accountHandler { return h.Delete }))
	mux.HandleFunc("GET /v1/gpu-endpoints/{id}/tokens", read(func(h handler) accountHandler { return h.ListTokens }))
	mux.HandleFunc("POST /v1/gpu-endpoints/{id}/tokens", write(func(h handler) accountHandler { return h.CreateToken }))
	mux.HandleFunc("DELETE /v1/gpu-endpoints/{id}/tokens/{name}", write(func(h handler) accountHandler { return h.RevokeToken }))
}
