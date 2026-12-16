package state

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// CloneInventoryPolicy says how a configuration or customer-data table's rows
// belong to a clone's source, so admission can name exactly the tables the
// source uses (ADR-20261024160000). A clone admits a source only when every
// table it holds rows in has an isolated strategy; tables it does not use
// cannot be omitted from a copy, so they never block.
//
// Owner is environment (Column holds the environment ID, or SlugColumn the
// environment slug beside project_id), project, app (the captured workloads),
// deployment (the captured source deployments), or account, org or platform
// for configuration outside the environment boundary. Via lists foreign-key
// hops [column, parent table, parent column] from the table to the one that
// carries the owner column.
//
// Strategy marks a table the clone deliberately does not copy: shared
// configuration every environment uses alike; derived rows the clone writes
// for the target from what it captured elsewhere (the target environment row
// and its workload heads); or target_identity, a physical identity the stage
// must not inherit (it gets its own, such as a generated stage URL instead of a
// custom domain). Unavailable names the blocker for a table whose rows have a
// strategy the clone cannot run yet.
type CloneInventoryPolicy struct {
	Owner       string      `json:"owner"`
	Column      string      `json:"column,omitempty"`
	SlugColumn  string      `json:"slug_column,omitempty"`
	Via         [][3]string `json:"via,omitempty"`
	Strategy    string      `json:"strategy,omitempty"`
	Unavailable string      `json:"unavailable,omitempty"`
	// Live names what a row must meet to count as the source's: a deleted
	// bucket, a retired queue binding or a revoked credential holds nothing a
	// clone would copy, and a row scoped to another environment is not the
	// source's. Conditions apply to the table itself.
	Live []CloneInventoryLiveCondition `json:"live,omitempty"`
	// LiveOnOwner inherits the owning table's live conditions on the final via hop.
	LiveOnOwner bool `json:"live_on_owner,omitempty"`
}

// CloneInventoryLiveCondition is exactly one test of Column: Null needs it to
// be NULL, Not needs it to differ from a fixed state, and SourceScope needs it
// (empty read as default) to be one of the source environment's slugs.
type CloneInventoryLiveCondition struct {
	Column      string `json:"column"`
	Null        bool   `json:"null,omitempty"`
	Not         string `json:"not,omitempty"`
	SourceScope bool   `json:"source_scope,omitempty"`
}

var cloneInventoryLiveValue = lazyregexp.New(`^[a-z_]{1,32}$`)

func validCloneInventoryLive(columns []string, live []CloneInventoryLiveCondition) bool {
	known := map[string]bool{}
	for _, column := range columns {
		known[column] = true
	}
	for _, condition := range live {
		tests := 0
		if condition.Null {
			tests++
		}
		if condition.Not != "" {
			tests++
			if !cloneInventoryLiveValue.MatchString(condition.Not) {
				return false
			}
		}
		if condition.SourceScope {
			tests++
		}
		if tests != 1 || !known[condition.Column] || !cloneInventoryIdentifier.MatchString(condition.Column) {
			return false
		}
	}
	return true
}

const (
	CloneInventoryEnvironment = "environment"
	CloneInventoryProject     = "project"
	CloneInventoryApp         = "app"
	CloneInventoryDeployment  = "deployment"
	CloneInventoryAccount     = "account"
	CloneInventoryOrg         = "org"
	CloneInventoryPlatform    = "platform"

	CloneInventoryShared         = "shared"
	CloneInventoryDerived        = "derived"
	CloneInventoryTargetIdentity = "target_identity"
	// CloneInventoryProductionOnly marks app-wide settings that stay with
	// production: the stage starts without them (ADR-20261104120000
	// amendment 2026-11-21).
	CloneInventoryProductionOnly = "production_only"
)

// Blocker codes for tables a source uses but the clone cannot copy.
const (
	CloneBlockerStrategyUnavailable       = "clone_strategy_unavailable"
	CloneBlockerDataStrategyUnavailable   = "isolated_data_strategy_unavailable"
	CloneBlockerDataCheckpointUnavailable = "data_checkpoint_unavailable"
	CloneBlockerWorkActivationUnavailable = "work_activation_unavailable"
	// A bound managed database without a restore window cannot be copied at
	// the clone's point in time (ADR-20261024224230).
	CloneBlockerPointInTimeRestoreUnavailable = "point_in_time_restore_unavailable"
	// A bound managed database login whose access a stage cannot copy, such
	// as Data API or Auth (ADR-590 amendment 2026-12-15).
	CloneBlockerPostgresAccessUnsupported = "postgres_access_unsupported"
	// A bucket setting the clone does not copy yet: CORS, lifecycle,
	// notifications, encryption, Object Lock, upload routes or per-version
	// protection (ADR-20261103160000).
	CloneBlockerObjectBucketSettingUnavailable = "object_bucket_setting_unavailable"
	// A bucket without versioning has no history to read at the clone's data
	// point (ADR-20261103160000).
	CloneBlockerObjectVersioningRequired = "object_versioning_required"
	// A bucket on a storage backend not yet qualified for clones
	// (ADR-20261103160000).
	CloneBlockerObjectStorageProviderUnqualified = "object_storage_provider_unqualified"
)

var cloneInventoryIdentifier = lazyregexp.New(`^[a-z_][a-z0-9_]{0,62}$`)

// Clone admission needs a frozen source and an isolated target copy; diff,
// qualification, promotion and rollback belong to full promotion.
var cloneAdmissionCapabilities = []string{CloneCapabilityCapture, CloneCapabilityMaterialize}

func validCloneInventory(policy ProjectEnvironmentCloneSchemaPolicy) bool {
	if _, declares := cloneSchemaRequiredCapabilities[policy.Kind]; !declares {
		return policy.Clone == nil
	}
	c := policy.Clone
	if c == nil || len(c.Via) > 3 || !validCloneInventoryLive(policy.Columns, c.Live) ||
		(c.LiveOnOwner && (len(c.Via) == 0 || len(c.Live) != 0)) {
		return false
	}
	for _, hop := range c.Via {
		for _, name := range hop {
			if !cloneInventoryIdentifier.MatchString(name) {
				return false
			}
		}
	}
	for _, name := range []string{c.Column, c.SlugColumn} {
		if name != "" && !cloneInventoryIdentifier.MatchString(name) {
			return false
		}
	}
	switch c.Strategy {
	case "":
	case CloneInventoryShared, CloneInventoryDerived, CloneInventoryTargetIdentity, CloneInventoryProductionOnly:
		if c.Unavailable != "" {
			return false
		}
	default:
		return false
	}
	switch c.Unavailable {
	case "", CloneBlockerDataCheckpointUnavailable, CloneBlockerWorkActivationUnavailable, CloneBlockerObjectBucketSettingUnavailable:
	default:
		return false
	}
	switch c.Owner {
	case CloneInventoryEnvironment:
		return (c.Column == "") != (c.SlugColumn == "")
	case CloneInventoryProject, CloneInventoryApp, CloneInventoryDeployment:
		return c.SlugColumn == ""
	case CloneInventoryAccount, CloneInventoryOrg, CloneInventoryPlatform:
		// Configuration outside the environment boundary is shared by every
		// environment; the clone neither copies nor isolates it.
		return c.Strategy == CloneInventoryShared && c.Column == "" && c.SlugColumn == "" && len(c.Via) == 0
	}
	return false
}

// cloneInventoryProbe is one table the source inventory must test for rows.
type cloneInventoryProbe struct {
	Table       string                        `json:"table"`
	Owner       string                        `json:"owner"`
	Column      string                        `json:"column,omitempty"`
	SlugColumn  string                        `json:"slug_column,omitempty"`
	Via         [][3]string                   `json:"via,omitempty"`
	Live        []CloneInventoryLiveCondition `json:"live,omitempty"`
	LiveOnOwner bool                          `json:"live_on_owner,omitempty"`
}

// cloneInventoryProbes lists, in table order, every table whose rows would
// matter to a clone: tables the clone carries or cannot carry, but not tables
// it deliberately leaves behind.
func cloneInventoryProbes(policies []ProjectEnvironmentCloneSchemaPolicy) ([]byte, error) {
	owners := make(map[string]*CloneInventoryPolicy, len(policies))
	for _, policy := range policies {
		owners[policy.TableName] = policy.Clone
	}
	probes := []cloneInventoryProbe{}
	for _, policy := range policies {
		if policy.Clone == nil || policy.Clone.Strategy != "" {
			continue
		}
		inventory := policy.Clone
		live := inventory.Live
		if inventory.LiveOnOwner {
			owner := owners[inventory.Via[len(inventory.Via)-1][1]]
			if owner == nil || len(owner.Live) == 0 || len(owner.Via) != 0 {
				return nil, fmt.Errorf("clone inventory for %s needs live conditions on its owner: %w", policy.TableName, ErrConflict)
			}
			live = owner.Live
		}
		probes = append(probes, cloneInventoryProbe{Table: policy.TableName, Owner: inventory.Owner,
			Column: inventory.Column, SlugColumn: inventory.SlugColumn, Via: inventory.Via, Live: live, LiveOnOwner: inventory.LiveOnOwner})
	}
	sort.Slice(probes, func(i, j int) bool { return probes[i].Table < probes[j].Table })
	return json.Marshal(probes)
}

// cloneInventoryBlockers names every table the source holds rows in that the
// clone cannot copy into an isolated target, in table order.
func cloneInventoryBlockers(policies []ProjectEnvironmentCloneSchemaPolicy, present map[string]bool) []ProjectEnvironmentCloneCoverageBlocker {
	blockers := []ProjectEnvironmentCloneCoverageBlocker{}
	for _, policy := range policies {
		if !present[policy.TableName] || policy.Clone == nil || policy.Clone.Strategy != "" {
			continue
		}
		code := ""
		switch {
		case policy.Clone.Unavailable != "":
			code = policy.Clone.Unavailable
		case !hasCloneCapabilities(policy, cloneAdmissionCapabilities):
			code = CloneBlockerStrategyUnavailable
			if policy.Kind == CloneSchemaData {
				code = CloneBlockerDataStrategyUnavailable
			}
		}
		if code != "" {
			blockers = append(blockers, ProjectEnvironmentCloneCoverageBlocker{Table: policy.TableName, Code: code})
		}
	}
	sort.Slice(blockers, func(i, j int) bool { return blockers[i].Table < blockers[j].Table })
	return blockers
}

func hasCloneCapabilities(policy ProjectEnvironmentCloneSchemaPolicy, required []string) bool {
	have := map[string]bool{}
	if policy.Capabilities != nil {
		for _, capability := range *policy.Capabilities {
			have[capability] = true
		}
	}
	for _, capability := range required {
		if !have[capability] {
			return false
		}
	}
	return true
}

// ProjectEnvironmentCloneInventoryError names the tables a clone's source uses
// that have no isolated strategy yet; no operation is created.
type ProjectEnvironmentCloneInventoryError struct {
	Blockers []ProjectEnvironmentCloneCoverageBlocker
}

func (e *ProjectEnvironmentCloneInventoryError) Error() string {
	if len(e.Blockers) == 0 {
		return "clone inventory unavailable"
	}
	return fmt.Sprintf("clone source uses %d tables without an isolated strategy, first %s (%s)", len(e.Blockers), e.Blockers[0].Table, e.Blockers[0].Code)
}

func (e *ProjectEnvironmentCloneInventoryError) Unwrap() error { return ErrConflict }

// cloneSourceBucketIDs lists, sorted and once each, the buckets the captured
// workloads bind.
func cloneSourceBucketIDs(records []projectCloneWorkloadRecord) []string {
	seen := map[string]bool{}
	ids := []string{}
	for _, record := range records {
		if record.snapshot.Bindings == nil {
			continue
		}
		for _, bucket := range record.snapshot.Bindings.Buckets {
			if !seen[bucket.ID] {
				seen[bucket.ID] = true
				ids = append(ids, bucket.ID)
			}
		}
	}
	sort.Strings(ids)
	return ids
}

// cloneBucketBlockers names each source bucket a clone cannot copy at its
// data point: one on a backend not qualified for clones, or without
// versioning (ADR-20261103160000). A bucket several workloads bind is named
// once; blockers are ordered by bucket name.
func cloneBucketBlockers(records []projectCloneWorkloadRecord, qualifiedBackends []string) []ProjectEnvironmentCloneCoverageBlocker {
	qualified := make(map[string]bool, len(qualifiedBackends))
	for _, backend := range qualifiedBackends {
		qualified[backend] = true
	}
	seen := map[string]bool{}
	blockers := []ProjectEnvironmentCloneCoverageBlocker{}
	for _, record := range records {
		if record.snapshot.Bindings == nil {
			continue
		}
		for _, bucket := range record.snapshot.Bindings.Buckets {
			if seen[bucket.ID] {
				continue
			}
			seen[bucket.ID] = true
			if !qualified[bucket.BackendID] {
				blockers = append(blockers, ProjectEnvironmentCloneCoverageBlocker{Table: "object_buckets", Resource: bucket.Name, Code: CloneBlockerObjectStorageProviderUnqualified})
			}
			if !bucket.VersioningEnabled {
				blockers = append(blockers, ProjectEnvironmentCloneCoverageBlocker{Table: "object_buckets", Resource: bucket.Name, Code: CloneBlockerObjectVersioningRequired})
			}
		}
	}
	sort.SliceStable(blockers, func(i, j int) bool { return blockers[i].Resource < blockers[j].Resource })
	return blockers
}
