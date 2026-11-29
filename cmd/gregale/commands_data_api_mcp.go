package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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

func (o dataAPIMCPOptions) validate(scope string) error {
	if !dataAPIDiagnosticAllowed(o.mode, "", "on", "off") {
		return errors.New("--mcp takes on or off")
	}
	if o.mode != "on" && (o.subject != "" || o.readOnly) {
		return errors.New("--mcp-subject and --mcp-read-only need --mcp on")
	}
	if o.mode != "" && scope != api.DefaultEnvScope {
		return errors.New("MCP data tools follow the app's platform URL; configure them on the default scope")
	}
	return api.ValidateDataAPIMCPSubject(o.subject)
}

// configureDataAPIMCP turns MCP data tools on or off. On: the slot's
// permissions, then its hash, then apid's copy of the key, so the key never
// serves with a previous key's permissions. A refused hand-off removes the
// hash again. Off: apid forgets the key before the slot is cleared.
func configureDataAPIMCP(ctx context.Context, client *api.Client, app string, o dataAPIMCPOptions, receipt *dataAPIConfigureReceipt) error {
	permissionsKey := dataAPIServerKeyPermissionsKey(api.DataAPIMCPServerKeySlot)
	switch o.mode {
	case "on":
		key, hash, err := newDataAPIServerKey()
		if err != nil {
			return fmt.Errorf("generate the MCP key: %w", err)
		}
		if o.readOnly {
			encoded, _ := json.Marshal(dataAPIServerKeyPermissions{Version: 1, Access: "read"})
			err = client.SetSecretWithScope(ctx, app, permissionsKey, string(encoded), api.DefaultEnvScope)
		} else {
			err = unsetDataAPISetting(ctx, client, app, permissionsKey, api.DefaultEnvScope)
		}
		if err != nil {
			return fmt.Errorf("store the MCP key permissions: %w", err)
		}
		if err = client.SetSecretWithScope(ctx, app, dataAPIMCPKeySetting, hash, api.DefaultEnvScope); err != nil {
			return fmt.Errorf("store the MCP key hash: %w", err)
		}
		settings, err := client.EnableDataAPIMCP(ctx, app, api.DataAPIMCPSettingsRequest{Key: key, Subject: o.subject, ReadOnly: o.readOnly})
		if err != nil {
			if undo := unsetDataAPISetting(ctx, client, app, dataAPIMCPKeySetting, api.DefaultEnvScope); undo != nil {
				err = errors.Join(err, fmt.Errorf("remove the unused MCP key hash: %w", undo))
			}
			return fmt.Errorf("hand the MCP key to the platform: %w", err)
		}
		receipt.MCP = &settings
	case "off":
		if err := client.DisableDataAPIMCP(ctx, app); err != nil {
			return fmt.Errorf("turn MCP data tools off: %w", err)
		}
		if err := unsetDataAPISetting(ctx, client, app, dataAPIMCPKeySetting, api.DefaultEnvScope); err != nil {
			return fmt.Errorf("remove the MCP key hash: %w", err)
		}
		if err := unsetDataAPISetting(ctx, client, app, permissionsKey, api.DefaultEnvScope); err != nil {
			return fmt.Errorf("remove the MCP key permissions: %w", err)
		}
		receipt.MCP = &api.DataAPIMCPSettingsResponse{App: app}
	default:
		return nil
	}
	receipt.Changed = append(receipt.Changed, "mcp")
	return nil
}

func printDataAPIMCPNote(o dataAPIMCPOptions, app string) {
	switch o.mode {
	case "on":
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
