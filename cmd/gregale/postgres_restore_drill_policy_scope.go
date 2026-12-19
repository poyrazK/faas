package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type restoreDrillPolicyScope struct {
	Organization   string `json:"organization,omitempty"`
	Project        string `json:"project"`
	ProjectID      string `json:"project_id"`
	Environment    string `json:"environment"`
	EnvironmentID  string `json:"environment_id"`
	BindingsSHA256 string `json:"bindings_sha256"`
}

type restoreDrillPolicyBindingRow struct {
	DatabaseID string                                `json:"database_id"`
	Bindings   []api.ProjectPromotionRecoveryBinding `json:"bindings"`
}

type restoreDrillPolicyInventory struct {
	ProjectID, EnvironmentID string
	Complete                 bool
	Databases                []restoreDrillPolicyBindingRow
}

func (s restoreDrillPolicyScope) valid() bool {
	digest, err := hex.DecodeString(s.BindingsSHA256)
	return api.ValidProjectSlug(s.Project) && api.ValidProjectEnvironmentSlug(s.Environment) &&
		validPostgresRestoreDrillRunID(s.ProjectID) && validPostgresRestoreDrillRunID(s.EnvironmentID) &&
		(s.Organization == "" || api.ValidateOrgSlug(s.Organization) == "") &&
		err == nil && len(digest) == sha256.Size && s.BindingsSHA256 == strings.ToLower(s.BindingsSHA256)
}

func readRestoreDrillPolicyInventory(ctx context.Context, client *api.Client, project, environment string, age time.Duration) (restoreDrillPolicyInventory, error) {
	// The backup endpoint takes a single destination snapshot of the PostgreSQL
	// bindings used for promotion. An explicit age also works without a saved
	// backup policy. Restore drill scheduling has its own verdict.
	view, err := client.GetProjectEnvironmentBackupCheck(ctx, project, environment, age)
	if err != nil {
		return restoreDrillPolicyInventory{}, err
	}
	inventory := restoreDrillPolicyInventory{
		ProjectID: view.ProjectID, EnvironmentID: view.EnvironmentID, Complete: view.InventoryComplete,
		Databases: make([]restoreDrillPolicyBindingRow, 0, len(view.Databases)),
	}
	if !validPostgresRestoreDrillRunID(view.ProjectID) || !validPostgresRestoreDrillRunID(view.EnvironmentID) {
		return inventory, restoreDrillPolicyScopeError("restore_drill_policy_inventory_invalid", "The inventory did not identify the project and environment.")
	}
	seenBindings := make(map[string]bool)
	for _, row := range view.Databases {
		if !validPostgresRestoreDrillRunID(row.BackupCheck.DatabaseID) {
			return inventory, restoreDrillPolicyScopeError("restore_drill_policy_inventory_invalid", "The inventory contains an invalid database identity.")
		}
		for _, b := range row.Bindings {
			if !validPostgresRestoreDrillRunID(b.BindingID) || seenBindings[b.BindingID] ||
				!validPostgresRestoreDrillRunID(b.AppID) || b.EnvironmentKey == "" || b.State == "" {
				return inventory, restoreDrillPolicyScopeError("restore_drill_policy_inventory_invalid", "The inventory contains an invalid or repeated binding identity.")
			}
			seenBindings[b.BindingID] = true
		}
		slices.SortFunc(row.Bindings, func(a, b api.ProjectPromotionRecoveryBinding) int {
			return cmp.Compare(a.BindingID, b.BindingID)
		})
		inventory.Databases = append(inventory.Databases, restoreDrillPolicyBindingRow{DatabaseID: row.BackupCheck.DatabaseID, Bindings: row.Bindings})
	}
	slices.SortFunc(inventory.Databases, func(a, b restoreDrillPolicyBindingRow) int {
		return cmp.Compare(a.DatabaseID, b.DatabaseID)
	})
	return inventory, nil
}

func (i restoreDrillPolicyInventory) bindingDigest() (string, error) {
	data, err := json.Marshal(i.Databases)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func checkRestoreDrillPolicyScope(ctx context.Context, client *api.Client, policy restoreDrillPolicy) error {
	scope := policy.Scope
	if scope.Organization != client.ProjectOrganization() {
		return restoreDrillPolicyScopeError("restore_drill_policy_environment_changed", "Select the organization or personal context used to review the policy.")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	inventory, err := readRestoreDrillPolicyInventory(ctx, client, scope.Project, scope.Environment, policy.Databases[0].age)
	if err != nil {
		return err
	}
	if !inventory.Complete {
		return restoreDrillPolicyScopeError("restore_drill_policy_inventory_incomplete", "Gregale could not confirm all destination database bindings.")
	}
	if scope.ProjectID != inventory.ProjectID || scope.EnvironmentID != inventory.EnvironmentID {
		return restoreDrillPolicyScopeError("restore_drill_policy_environment_changed", "The project or environment identity changed after review.")
	}
	required := make([]string, 0, len(policy.Databases))
	for _, target := range policy.Databases {
		required = append(required, target.DatabaseID)
	}
	slices.Sort(required)
	live := make([]string, 0, len(inventory.Databases))
	for _, row := range inventory.Databases {
		live = append(live, row.DatabaseID)
	}
	if !slices.Equal(required, live) {
		return restoreDrillPolicyScopeError("restore_drill_policy_database_coverage_changed", "The policy database list differs from the current destination inventory.")
	}
	digest, err := inventory.bindingDigest()
	if err != nil {
		return err
	}
	if scope.BindingsSHA256 != digest {
		return restoreDrillPolicyScopeError("restore_drill_policy_bindings_changed", "A destination database binding changed after review.")
	}
	return nil
}

func restoreDrillPolicyScopeError(code, detail string) error {
	return &api.APIError{Problem: *api.NewProblem(http.StatusBadRequest, code, "Restore drill policy coverage could not be confirmed", detail).
		WithHint("Run postgres drill policy plan again and review the destination bindings before updating the policy.")}
}
