// adr: 20261218082208

package mcpmanagement

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// Secret sync tools mirror list, get and run (ADR-20261218082208 §7).
// Creating a sync and setting its token stay CLI and API only, so a provider
// token is never pasted into an agent transcript, and a run here cannot
// confirm a large removal: only a person applies one.
//
// The syncs are those of the connection's owner: the organization it acts
// in, or the personal account. An app in an organization is synced by the
// organization, so its syncs are not on the personal routes.

type secretSyncListArgs struct {
	App string `json:"app" jsonschema:"app slug whose syncs to list"`
}

type secretSyncArgs struct {
	App    string `json:"app" jsonschema:"app slug the sync writes to"`
	SyncID string `json:"sync_id" jsonschema:"sync ID from gregale_list_secret_syncs"`
}

func registerSecretSyncTools(s *mcp.Server, m *management) {
	register(s, m, "gregale_list_secret_syncs", "List the provider syncs (doppler:<project>/<config> or op://<vault>/<item>) that keep the selected app's sealed secrets in step: status, last run, error code and key names. Never returns a value or token.", m.listSecretSyncs)
	register(s, m, "gregale_get_secret_sync", "Read one provider sync of the selected app: status, owned key names, the last run's changed keys and error code. Never returns a value or token.", m.getSecretSync)
	if m.opts.AllowWrites && m.hasCapability(api.ScopeSecretsWrite) {
		registerTool(s, m, "gregale_run_secret_sync", "Run one provider sync of the selected app now and return what changed (key names only). A run that would remove most of the sync's keys stays paused: only a person can apply it with `gregale env sync run <id> --confirm-removals`.", false, m.runSecretSync)
	}
}

func (m *management) listSecretSyncs(ctx context.Context, a secretSyncListArgs) (any, error) {
	if a.App == "" {
		return nil, invalid("invalid_argument", "app is required")
	}
	out, err := m.client.ListSecretSyncs(ctx, m.opts.Org)
	if err != nil {
		return nil, err
	}
	syncs := []api.SecretSync{}
	for _, s := range out.Syncs {
		if s.Target.Kind == "app" && s.Target.App == a.App {
			syncs = append(syncs, s)
		}
	}
	return map[string]any{"app": a.App, "syncs": syncs}, nil
}

func (m *management) getSecretSync(ctx context.Context, a secretSyncArgs) (any, error) {
	out, err := m.secretSyncOfApp(ctx, a)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (m *management) runSecretSync(ctx context.Context, a secretSyncArgs) (any, error) {
	if _, err := m.secretSyncOfApp(ctx, a); err != nil {
		return nil, err
	}
	return m.client.RunSecretSync(ctx, m.opts.Org, a.SyncID, api.RunSecretSyncRequest{})
}

// secretSyncOfApp reads a sync and refuses one that writes to another app,
// so app consent covers it.
func (m *management) secretSyncOfApp(ctx context.Context, a secretSyncArgs) (api.SecretSyncResponse, error) {
	if a.App == "" || a.SyncID == "" {
		return api.SecretSyncResponse{}, invalid("invalid_argument", "app and sync_id are required")
	}
	out, err := m.client.GetSecretSync(ctx, m.opts.Org, a.SyncID)
	if err != nil {
		return api.SecretSyncResponse{}, err
	}
	if out.Sync == nil || out.Sync.Target.Kind != "app" || out.Sync.Target.App != a.App {
		return api.SecretSyncResponse{}, invalid("app_access_denied", "the sync does not write to "+a.App)
	}
	return out, nil
}
