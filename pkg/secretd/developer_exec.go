package secretd

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/pki"
)

// rpcOpenAppSecretsForDeveloper is ADR-20261128195037 §3 (`gregale env exec`).
const rpcOpenAppSecretsForDeveloper = "OpenAppSecretsForDeveloper"

// DeveloperExecStore is the optional store surface for env exec.
type DeveloperExecStore interface {
	// DeveloperExecScopeProtected reports whether scope is a protected
	// environment of appID's project.
	DeveloperExecScopeProtected(ctx context.Context, appID, scope string) (bool, error)
	// AppSecretKeysInScope lists appID's sealed keys in scope.
	AppSecretKeysInScope(ctx context.Context, appID, scope string) ([]string, error)
	// RecordDeveloperOpen appends the audit row before any value leaves,
	// unless userID already has limit opens since a time; the count and the
	// append are atomic per person, so concurrent opens cannot overshoot.
	// It reports whether the open was recorded.
	RecordDeveloperOpen(ctx context.Context, accountID, appID, scope, userID string, entries int, since time.Time, limit int) (bool, error)
	// DeveloperOpensSince counts userID's opens since a time.
	DeveloperOpensSince(ctx context.Context, userID string, since time.Time) (int, error)
}

// developerExecRefused reports whether env exec may never open scope:
// production scopes (state.IsProductionScope: unscoped, default, production)
// are refused here even when apid allowed the request.
func developerExecRefused(scope string) bool {
	return scope == "" || scope == api.DefaultEnvScope || scope == "production" || api.ValidateScope(scope) != nil
}

// OpenAppSecretsForDeveloper implements secretdpb.SecretdServer. Only apid's
// developer-exec leaf may call it; secretd checks the scope itself, reads the
// app's rows itself and records the open with the person before answering.
func (s *Server) OpenAppSecretsForDeveloper(ctx context.Context, req *secretdpb.OpenAppSecretsForDeveloperRequest) (*secretdpb.OpenAppSecretsForDeveloperResponse, error) {
	refuse := func(reason string, code codes.Code, msg string) (*secretdpb.OpenAppSecretsForDeveloperResponse, error) {
		s.metrics.refuse(rpcOpenAppSecretsForDeveloper, reason)
		return nil, rpcErr(code, msg)
	}
	name, err := s.peerNode(ctx)
	if err != nil || name != pki.ApidDeveloperExecClient {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "env exec opens require apid's developer-exec identity")
	}
	store, ok := s.store.(DeveloperExecStore)
	if !ok || len(s.identities) == 0 {
		return refuse(ReasonNotAuthorized, codes.FailedPrecondition, "secretd cannot open values for env exec")
	}
	appID, scope, userID := req.GetAppId(), req.GetScope(), req.GetUserId()
	if appID == "" || userID == "" {
		return refuse(ReasonNotAuthorized, codes.InvalidArgument, "secretd needs an app id and a user id")
	}
	if developerExecRefused(scope) {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "env exec never opens production values")
	}
	protected, err := store.DeveloperExecScopeProtected(ctx, appID, scope)
	if err != nil {
		s.log.Error("secretd: env exec protection lookup", "app_id", logsanitize.Field(appID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not check the environment's protection")
	}
	if protected {
		return refuse(ReasonNotAuthorized, codes.PermissionDenied, "env exec never opens a protected environment's values")
	}
	window := s.now().Add(-time.Hour)
	opens, err := store.DeveloperOpensSince(ctx, userID, window)
	if err != nil {
		s.log.Error("secretd: env exec open count", "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not count the person's opens")
	}
	if opens >= api.EnvExecOpensPerHour {
		return refuse(ReasonBudgetExhausted, codes.ResourceExhausted, fmt.Sprintf("env exec allows %d opens per person per hour", api.EnvExecOpensPerHour))
	}
	target, err := s.store.AppTarget(ctx, appID)
	if err != nil {
		return refuse(ReasonNotAuthorized, codes.NotFound, "secretd found no such app")
	}
	keys, err := store.AppSecretKeysInScope(ctx, appID, scope)
	if err != nil {
		s.log.Error("secretd: env exec key list", "app_id", logsanitize.Field(appID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not list the scope's keys")
	}
	// A key removed between the listing and the open is left out.
	values, _, err := s.openVerificationSecrets(ctx, appID, scope, target.AccountID, keys)
	if err != nil {
		s.log.Warn("secretd: refused env exec envelope", "app_id", logsanitize.Field(appID), "err", err)
		return refuse(envelopeReason(err), codes.FailedPrecondition, "secretd refused an envelope: "+err.Error())
	}
	// The record precedes the plaintext: an open that cannot be recorded
	// does not happen.
	recorded, err := store.RecordDeveloperOpen(ctx, target.AccountID, appID, scope, userID, len(values), window, api.EnvExecOpensPerHour)
	if err != nil {
		clear(values)
		s.log.Error("secretd: record env exec open", "app_id", logsanitize.Field(appID), "err", err)
		return nil, rpcErr(codes.Unavailable, "secretd could not record the open")
	}
	if !recorded {
		clear(values)
		return refuse(ReasonBudgetExhausted, codes.ResourceExhausted, fmt.Sprintf("env exec allows %d opens per person per hour", api.EnvExecOpensPerHour))
	}
	s.metrics.open(rpcOpenAppSecretsForDeveloper, "developer")
	return &secretdpb.OpenAppSecretsForDeveloperResponse{Values: values}, nil
}
