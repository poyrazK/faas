package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

// MCP data tools (ADR-20261129150000): `data-api configure NAME --mcp on`
// stores a server key in slot m and hands the key to apid, which sends
// agents' reads and approved writes with it. Row-level security applies,
// as --mcp-subject when it is set.

const dataAPIMCPKeySetting = "DATA_API_SERVER_KEY_M_SHA256"

type dataAPIMCPOptions struct {
	mode     string
	subject  string
	readOnly bool
}

// validate checks the options. A scope other than the default names a stage
// environment, which keeps its own key (ADR-590 amendment 2026-12-18).
func (o dataAPIMCPOptions) validate(scope string) error {
	if !dataAPIDiagnosticAllowed(o.mode, "", "on", "off") {
		return errors.New("--mcp takes on or off")
	}
	if o.mode != "on" && (o.subject != "" || o.readOnly) {
		return errors.New("--mcp-subject and --mcp-read-only need --mcp on")
	}
	if o.mode != "" && scope == api.PreviewEnvScope {
		return errors.New("MCP data tools do not run on PR previews; configure them on the default scope or a stage environment")
	}
	return api.ValidateDataAPIMCPSubject(o.subject)
}

// configureDataAPIMCP turns MCP data tools on or off. On: clear the slot's
// permissions, store its hash, then hand apid the key. apid enforces
// --mcp-read-only itself (only the read route), and the read route reaches
// the runtime only with GET, which PostgREST runs in a read-only
// transaction; slot permissions would also refuse read-only functions and
// the index inventory. A refused hand-off leaves apid holding a key whose
// hash is gone, so MCP is turned off entirely rather than left broken.
// Off: apid forgets the key before the slot is cleared.
func configureDataAPIMCP(ctx context.Context, client *api.Client, app, scope string, o dataAPIMCPOptions, receipt *dataAPIConfigureReceipt) error {
	permissionsKey := dataAPIServerKeyPermissionsKey(api.DataAPIMCPServerKeySlot)
	switch o.mode {
	case "on":
		key, hash, err := newDataAPIServerKey()
		if err != nil {
			return fmt.Errorf("generate the MCP key: %w", err)
		}
		if err = unsetDataAPISetting(ctx, client, app, permissionsKey, scope); err != nil {
			return fmt.Errorf("clear the MCP key permissions: %w", err)
		}
		if err = client.SetSecretWithScope(ctx, app, dataAPIMCPKeySetting, hash, scope); err != nil {
			return fmt.Errorf("store the MCP key hash: %w", err)
		}
		settings, err := client.EnableDataAPIMCPIn(ctx, app, scope, api.DataAPIMCPSettingsRequest{Key: key, Subject: o.subject, ReadOnly: o.readOnly})
		if err != nil {
			// apid may still hold a previous key, which no longer matches the
			// stored hash: forget it too so status says off, not enabled.
			if undo := client.DisableDataAPIMCPIn(ctx, app, scope); undo != nil {
				err = errors.Join(err, fmt.Errorf("turn MCP data tools off: %w", undo))
			}
			if undo := unsetDataAPISetting(ctx, client, app, dataAPIMCPKeySetting, scope); undo != nil {
				err = errors.Join(err, fmt.Errorf("remove the unused MCP key hash: %w", undo))
			}
			return fmt.Errorf("hand the MCP key to the platform; MCP data tools are off, run the command again: %w", err)
		}
		receipt.MCP = &settings
	case "off":
		if err := client.DisableDataAPIMCPIn(ctx, app, scope); err != nil {
			return fmt.Errorf("turn MCP data tools off: %w", err)
		}
		if err := unsetDataAPISetting(ctx, client, app, dataAPIMCPKeySetting, scope); err != nil {
			return fmt.Errorf("remove the MCP key hash: %w", err)
		}
		if err := unsetDataAPISetting(ctx, client, app, permissionsKey, scope); err != nil {
			return fmt.Errorf("remove the MCP key permissions: %w", err)
		}
		receipt.MCP = &api.DataAPIMCPSettingsResponse{App: app, Environment: dataAPIMCPEnvironment(scope)}
	default:
		return nil
	}
	receipt.Changed = append(receipt.Changed, "mcp")
	return nil
}

func printDataAPIMCPNote(o dataAPIMCPOptions, app string, restarted bool) {
	switch o.mode {
	case "on":
		if !restarted {
			PrintWarn(os.Stderr, "MCP data tools answer 401 until %s restarts with the new key; run the command without --no-restart to restart it now", app)
		}
		who := "with the server key's role and no subject, so owner-only policies return no rows"
		if o.subject != "" {
			who = "as subject " + o.subject
		}
		access := "read and, after a person approves each one, write"
		if o.readOnly {
			access = "read"
		}
		_, _ = fmt.Fprintf(osStdout, "Agents connected to Gregale's MCP server can now %s %s's data %s. Row-level security still applies.\n", access, app, who)
	case "off":
		_, _ = fmt.Fprintf(osStdout, "MCP data tools are off for %s.\n", app)
	}
}

// dataAPIMCPEnvironment is the stage a scope names, "" for production.
func dataAPIMCPEnvironment(scope string) string {
	if scope == "" || scope == api.DefaultEnvScope || scope == "production" {
		return ""
	}
	return scope
}
