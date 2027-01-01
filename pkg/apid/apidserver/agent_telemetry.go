package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/agenttelemetry"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// configureAgentTelemetry wires the OpenTelemetry export of agent runs
// (ADR-20261222121500 amendment 4). The routes and the sender are off until
// FAAS_AGENT_TELEMETRY=1.
func (s *server) configureAgentTelemetry(getenv func(string) string) {
	h := &agenttelemetry.Handler{Enabled: getenv("FAAS_AGENT_TELEMETRY") == "1", OpenSecret: s.openTelemetrySecret, CheckEgress: resolveAndCheckEgress,
		Audit: func(ctx context.Context, action, accountID string, fields map[string]any) {
			s.audit.Emit(ctx, action, &accountID, fields)
		},
		Failed: func(ctx context.Context, operation string, err error) *api.Problem {
			s.log.ErrorContext(ctx, "agent telemetry", "operation", operation, "err", err)
			return api.ErrInternal("")
		}}
	if store, ok := s.agentStore(); ok {
		h.Store = store
	}
	s.agentTelemetry = h
}

func (s *server) agentStore() (*agentstore.Store, bool) {
	if s.agentAPI == nil {
		return nil, false
	}
	store, ok := s.agentAPI.Store.(*agentstore.Store)
	return store, ok
}

// openTelemetrySecret has secretd open a secret group value that an account
// sends to its own endpoint. It is the same act as sending one to an outside
// agent, so it uses the same leaf and RPC; the destination's ID is logged.
func (s *server) openTelemetrySecret(ctx context.Context, accountID, group, key, destinationID string) ([]byte, error) {
	open := s.a2aCredentialOpener.Load()
	if open == nil {
		return nil, &agenttelemetry.SecretRefused{Reason: "secret group credentials are not on for this control plane"}
	}
	value, err := (*open)(ctx, accountID, group, key, destinationID)
	var refused *agents.A2ACredentialRefused
	if errors.As(err, &refused) {
		return nil, &agenttelemetry.SecretRefused{Reason: refused.Reason}
	}
	return value, err
}

// runAgentTelemetry sends finished runs until ctx ends.
func (s *server) runAgentTelemetry(ctx context.Context) {
	store, ok := s.agentStore()
	if !ok || s.agentTelemetry == nil || !s.agentTelemetry.Enabled {
		return
	}
	r := &agenttelemetry.Runner{Store: store, Run: s.agentAPI.TraceRun, OpenSecret: s.openTelemetrySecret, Log: s.log}
	r.Loop(ctx)
}

func (s *server) agentTelemetryRoute(serve func(*agenttelemetry.Handler, http.ResponseWriter, *http.Request, state.Account)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.agentTelemetry == nil {
			api.WriteProblem(w, api.ErrCapacity("the agent API is unavailable on this control-plane host"))
			return
		}
		serve(s.agentTelemetry, w, r, acct)
	}
}
