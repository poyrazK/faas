package apidserver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/clonevalues"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/authsettings"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	mcpkeystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// cloneValueTransform returns the transform a full clone's materialization
// applies to the stage's values (ADR-590 amendment 2026-12-18): fresh Auth
// signing keys, held Auth email and SMS, and in-project production URLs
// moved to the stage. It reads the source's hosts now, so the transform itself
// only computes inside the materialization transaction. It never opens a
// customer secret: URL secrets are matched by fingerprint. Sealing is needed
// only when an app gets a new secret value, so a clone whose apps change no
// secrets materializes where sealing is not configured.
func (s *server) cloneValueTransform(ctx context.Context, op state.ProjectEnvironmentCloneOperation) (state.ProjectEnvironmentCloneValueTransform, error) {
	hosts, err := s.cloneProductionHosts(ctx, op)
	if err != nil {
		return nil, fmt.Errorf("production hosts: %w", err)
	}
	mcp, err := s.cloneMCPSourceKeys(ctx, op)
	if err != nil {
		return nil, fmt.Errorf("MCP keys: %w", err)
	}
	seal := s.dataAPIMCPHandler().Seal
	recipient, hmacKey := runtimeSecretRecipient(), hostHMACKeyBytes()
	account, err := state.ProjectResourceAccountByID(ctx, s.store, op.ProjectID)
	if err != nil {
		return nil, err
	}
	maxBytes := api.MustLimitsFor(account.Plan).SecretValueMaxBytes
	var fingerprint func(string) string
	if len(hmacKey) > 0 {
		fingerprint = func(value string) string {
			hash, err := secretbox.ValueFingerprint([]byte(value), hmacKey)
			if err != nil {
				return ""
			}
			return hash
		}
	}
	now := time.Now().UTC()
	return func(environmentID string, apps []state.ProjectEnvironmentCloneAppValues) (map[string]state.ProjectEnvironmentCloneValueOverride, error) {
		copied := map[string]bool{}
		for _, app := range apps {
			copied[app.AppID] = true
		}
		stageHost := map[string]string{}
		for host, appID := range hosts {
			if copied[appID] {
				if next := hostidentity.BuildEnvironmentHost(hostidentity.DeploySuffix(), environmentID, appID); next != "" {
					stageHost[host] = next
				}
			}
		}
		out := map[string]state.ProjectEnvironmentCloneValueOverride{}
		for _, app := range apps {
			names, captured := make([]string, 0, len(app.Secrets)), map[string]state.ProjectEnvironmentCloneSecretValue{}
			for _, secret := range app.Secrets {
				names = append(names, secret.Key)
				captured[secret.Key] = secret
			}
			change, err := clonevalues.Plan(clonevalues.App{Variables: app.Variables, Secrets: names}, clonevalues.Options{
				StageHost: stageHost, SecretHash: func(key string) string { return captured[key].ValueHash }, Fingerprint: fingerprint,
				NewSigningKey: authsettings.NewSigningKey, NewJWTSecret: clonevalues.NewJWTSecret, Now: now})
			if err != nil {
				return nil, fmt.Errorf("app %s: %w", app.AppID, err)
			}
			mcpKey, err := clonevalues.PlanMCP(&change, clonevalues.App{Variables: app.Variables, Secrets: names}, mcp.apps[app.AppID], clonevalues.NewMCPKey)
			if err != nil {
				return nil, fmt.Errorf("app %s: %w", app.AppID, err)
			}
			if change.Empty() {
				continue
			}
			if len(change.Secrets) > 0 && (recipient == nil || fingerprint == nil) {
				return nil, fmt.Errorf("app %s: new secret values need sealing, which is not configured", app.AppID)
			}
			override, err := sealCloneValueChange(op.AccountID, change, captured, recipient, fingerprint, maxBytes)
			if err != nil {
				return nil, fmt.Errorf("app %s: %w", app.AppID, err)
			}
			if mcpKey != "" {
				sealed, err := seal(dataapimcp.EnvironmentNamespace(app.AppID, environmentID), []byte(mcpKey))
				if err != nil {
					return nil, fmt.Errorf("app %s: seal the stage MCP key: %w", app.AppID, err)
				}
				override.DataAPIMCPKey = &state.ProjectEnvironmentCloneMCPKey{Sealed: sealed, SourceEnvironmentID: mcp.sourceEnvironmentID}
			}
			out[app.AppID] = override
		}
		return out, nil
	}, nil
}

// cloneMCPSources names the source environment's Data API MCP keys: the
// environment ("" for production) and the project apps that hold one.
type cloneMCPSources struct {
	sourceEnvironmentID string
	apps                map[string]bool
}

// cloneMCPSourceKeys reads which of the project's apps have MCP data tools on
// in the source environment, so the transform issues each of them a stage key
// (ADR-590 amendment 2026-12-18). The materialization copies the key's
// subject, modes and agent scopes in its own transaction.
func (s *server) cloneMCPSourceKeys(ctx context.Context, op state.ProjectEnvironmentCloneOperation) (cloneMCPSources, error) {
	out := cloneMCPSources{apps: map[string]bool{}}
	if s.dataAPIMCPKeys == nil {
		return out, nil
	}
	keys := s.dataAPIMCPKeys
	if !state.IsProductionScope(op.SourceEnvironment) {
		source, err := s.store.ProjectEnvironmentBySlug(ctx, op.AccountID, op.ProjectID, op.SourceEnvironment)
		if err != nil {
			return out, err
		}
		if s.dataAPIMCPEnvironmentKeys == nil {
			return out, nil
		}
		out.sourceEnvironmentID, keys = source.ID, s.dataAPIMCPEnvironmentKeys(source.ID)
	}
	apps, err := s.store.ListApps(ctx, op.AccountID)
	if err != nil {
		return out, err
	}
	for _, app := range apps {
		if app.ProjectID != op.ProjectID || app.Status == state.AppDeleted {
			continue
		}
		_, err := keys.Get(ctx, op.AccountID, app.ID)
		switch {
		case err == nil:
			out.apps[app.ID] = true
		case !errors.Is(err, mcpkeystore.ErrNotFound):
			return out, err
		}
	}
	return out, nil
}

// sealCloneValueChange seals the change's new secret values as app secrets
// are sealed (sealSecretValue).
func sealCloneValueChange(accountID string, change clonevalues.Change, captured map[string]state.ProjectEnvironmentCloneSecretValue,
	recipient *agekey.Recipient, fingerprint func(string) string, maxBytes int) (state.ProjectEnvironmentCloneValueOverride, error) {
	override := state.ProjectEnvironmentCloneValueOverride{DropVariables: change.DropVariables, DropSecrets: change.DropSecrets}
	if len(change.Variables) > 0 {
		override.Variables = change.Variables
	}
	keys := make([]string, 0, len(change.Secrets))
	for key := range change.Secrets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := change.Secrets[key]
		ciphertext, err := secretbox.SealOneBound(recipient, runtimeSecretBinding(accountID), key, value, maxBytes)
		if err != nil {
			return override, fmt.Errorf("seal %s: %w", key, err)
		}
		hash := fingerprint(value)
		if hash == "" {
			return override, fmt.Errorf("fingerprint %s", key)
		}
		class := captured[key].SecretClass
		if class == "" {
			class = state.SecretClassPersistent
		}
		override.Secrets = append(override.Secrets, state.ProjectEnvironmentCloneSecretValue{Key: key, Ciphertext: ciphertext, Kid: recipient.String(),
			ValueHash: hash, SecretClass: class})
	}
	return override, nil
}

// cloneProductionHosts maps each lower-case host of the project's apps in the
// source to its app: the app's primary host on every app domain, its
// verified custom domains for the source, and, when the source is a stage,
// the app's host in that stage. A host two apps claim is left out.
func (s *server) cloneProductionHosts(ctx context.Context, op state.ProjectEnvironmentCloneOperation) (map[string]string, error) {
	source, err := s.store.ProjectEnvironmentBySlug(ctx, op.AccountID, op.ProjectID, op.SourceEnvironment)
	if err != nil {
		return nil, err
	}
	apps, err := s.store.ListApps(ctx, op.AccountID)
	if err != nil {
		return nil, err
	}
	hosts, ambiguous := map[string]string{}, map[string]bool{}
	add := func(host, appID string) {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if host == "" || ambiguous[host] {
			return
		}
		if other, ok := hosts[host]; ok && other != appID {
			delete(hosts, host)
			ambiguous[host] = true
			return
		}
		hosts[host] = appID
	}
	for _, app := range apps {
		if app.ProjectID != op.ProjectID || app.Status == state.AppDeleted {
			continue
		}
		for _, domain := range hostidentity.Configured().AppDomains() {
			add(hostidentity.BuildPrimaryAppHost(hostidentity.AppsSuffix(domain), app.Slug), app.ID)
		}
		if !state.IsProductionScope(op.SourceEnvironment) {
			add(hostidentity.BuildEnvironmentHost(hostidentity.DeploySuffix(), source.ID, app.ID), app.ID)
		}
		domains, err := s.store.ListDomainsForApp(ctx, app.ID)
		if err != nil {
			return nil, err
		}
		for _, domain := range domains {
			if !domain.VerifiedAt.IsZero() && (domain.EnvironmentID == "" || domain.EnvironmentID == source.ID) {
				add(domain.Domain, app.ID)
			}
		}
	}
	return hosts, nil
}
