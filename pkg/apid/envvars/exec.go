package envvars

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ADR-20261128195037 §3: `gregale env exec` runs a local command with a
// non-production scope's environment. apid checks the person; secretd checks
// the scope again, opens the values and records the open.

// Opener opens a scope's sealed values for one person.
type Opener interface {
	OpenAppSecretsForDeveloper(ctx context.Context, appID, scope, userID string) (map[string]string, error)
}

type secretdOpener struct{ client secretdpb.SecretdClient }

func (o secretdOpener) OpenAppSecretsForDeveloper(ctx context.Context, appID, scope, userID string) (map[string]string, error) {
	resp, err := o.client.OpenAppSecretsForDeveloper(ctx, &secretdpb.OpenAppSecretsForDeveloperRequest{AppId: appID, Scope: scope, UserId: userID})
	return resp.GetValues(), err
}

// DialConfig is where apid reaches secretd for env exec and the
// developer-exec leaf it presents. apid reads it from its own environment.
type DialConfig struct {
	Target, CertPath, KeyPath, CAPath string
}

// DialOpener dials secretd with apid's developer-exec leaf. Without the
// leaf (the operator has not set faas_env_exec_enabled) it returns nil and
// env exec stays off.
func DialOpener(ctx context.Context, cfg DialConfig) (Opener, error) {
	target, cert, key, ca := cfg.Target, cfg.CertPath, cfg.KeyPath, cfg.CAPath
	if strings.TrimSpace(target) == "" || strings.TrimSpace(cert) == "" {
		return nil, nil
	}
	if strings.TrimSpace(key) == "" || strings.TrimSpace(ca) == "" {
		return nil, fmt.Errorf("env exec requires its TLS key and CA paths")
	}
	tls, err := wire.LoadClientTLSConfigWithPrefix("apid_env_exec_", cert, key, ca)
	if err != nil {
		return nil, err
	}
	if tls == nil {
		return nil, fmt.Errorf("env exec requires mutual TLS")
	}
	tls.ServerName = pki.SecretdServerName
	conn, err := wire.Dial(ctx, target, tls)
	if err != nil {
		return nil, err
	}
	return secretdOpener{client: secretdpb.NewSecretdClient(conn)}, nil
}

// StepUpTTL is how recent a browser session's authenticator check must be
// for env exec (§3.3).
const StepUpTTL = 15 * time.Minute

// PersonalKey reports whether key is a person's own full-access key, the
// only kind of key env exec admits (§3.3).
func PersonalKey(key *state.APIKey) bool {
	return key.AppID == "" && !key.ProjectLimited && key.PlatformTenantID == "" &&
		key.HostingSiteID == "" && slices.Contains(key.Scopes, api.ScopeAdmin)
}

// OpenProblem maps secretd's refusal of an open to the API problem.
func OpenProblem(scope string, err error) *api.Problem {
	switch status.Code(err) {
	case codes.PermissionDenied:
		return api.ErrEnvExecProductionRefused(scope)
	case codes.ResourceExhausted:
		return api.ErrEnvExecRateLimited()
	}
	slog.Warn("apid: env exec open failed", "err", err)
	return api.ErrCapacity("could not open the environment's values; try again")
}

// Response merges plain values under sealed ones, as at runtime.
func Response(slug, scope string, plain, sealed map[string]string) api.EnvExecResponse {
	resp := api.EnvExecResponse{App: slug, Scope: scope, Variables: make(map[string]string, len(plain)+len(sealed)), SealedKeys: []string{}}
	for key, value := range plain {
		resp.Variables[key] = value
	}
	for key, value := range sealed {
		resp.Variables[key] = value
		resp.SealedKeys = append(resp.SealedKeys, key)
	}
	sort.Strings(resp.SealedKeys)
	return resp
}

// ScopeOrDefault names the default scope for an empty one.
func ScopeOrDefault(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}

// ExecStore is the part of the state store env exec reads.
type ExecStore interface {
	ListAppEnvInScope(ctx context.Context, accountID, appID, scope string) ([]state.AppEnv, error)
	ListAppSecretsInScope(ctx context.Context, accountID, appID, scope string) ([]state.AppSecret, error)
	ProjectEnvironmentConfigLatest(ctx context.Context, accountID, projectID, environmentSlug string) (state.ProjectEnvironmentConfig, error)
}

type environmentLookup interface {
	ProjectEnvironmentBySlug(ctx context.Context, accountID, projectID, slug string) (state.ProjectEnvironment, error)
}

// ScopeKnown reports whether scope names one of the app's environments: its
// project's environment, or a scope holding values. A mistyped name would
// otherwise run with only the default scope's (production's) plain values.
func ScopeKnown(ctx context.Context, store ExecStore, app state.App, scope string) (bool, error) {
	if lookup, ok := store.(environmentLookup); ok && app.ProjectID != "" {
		_, err := lookup.ProjectEnvironmentBySlug(ctx, app.AccountID, app.ProjectID, scope)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, state.ErrNotFound) {
			return false, err
		}
	}
	plain, err := store.ListAppEnvInScope(ctx, app.AccountID, app.ID, scope)
	if err != nil || len(plain) > 0 {
		return len(plain) > 0, err
	}
	sealed, err := store.ListAppSecretsInScope(ctx, app.AccountID, app.ID, scope)
	return len(sealed) > 0, err
}

// PlainValues returns the scope's readable values in runtime order (§3.1):
// the project environment's configuration (ADR-1136), then the app's
// default-scope plain variables (ADR-090 D4: the default scope layers under
// every scope), then the scope's own. A PR preview inherits no project
// configuration, as at runtime. Sealed default-scope values are production's
// and stay closed, as do the project environment's shared secrets
// (ADR-1139).
func PlainValues(ctx context.Context, store ExecStore, app state.App, scope string) (map[string]string, error) {
	out := map[string]string{}
	if app.ProjectID != "" && app.PreviewOfSlug == "" {
		config, err := store.ProjectEnvironmentConfigLatest(ctx, app.AccountID, app.ProjectID, scope)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, err
		}
		if err == nil {
			inherited, err := api.ProjectEnvironmentConfigEnv(config.Values)
			if err != nil {
				return nil, err
			}
			for key, value := range inherited {
				out[key] = value
			}
		}
	}
	for _, layer := range []string{"default", scope} {
		rows, err := store.ListAppEnvInScope(ctx, app.AccountID, app.ID, layer)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.Key] = row.Value
		}
	}
	return out, nil
}
