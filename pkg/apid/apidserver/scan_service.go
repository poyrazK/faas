package apidserver

// scan_service.go — Phase 3 scan service.
//
// Inputs:  a multipart upload (source=<tar.gz>) + form fields
//          (project_slug, repo_full_name, production_branch, install_id, only).
// Outputs: a scanPlanResponse carrying Workloads + Managed + Crons
//          + ProjectScanSource + canApply + planToken, or a
//          *api.Problem describing why the scan was rejected.
//
// The split between this file and handlers_decompose.go is
// intentional: handlers stay ≤50 lines (project guideline) and
// orchestrate the auth/middleware/notifier boundary; this file is
// pure logic and unit-testable from an httptest harness.
//
// planToken is a base64-JSON blob carrying source and project-binding identity.
// The apply handler verifies SHA-256(uploaded_bytes) == Hash; if it
// doesn't, it re-runs the scan from scratch and re-evaluates the
// quota gate before persisting. This keeps the server authoritative
// — the plan is an optimization for the interactive flow, not a
// trust token.

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/buildimagepins"
	"github.com/onebox-faas/faas/pkg/apid/deploystaging"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/apid/projectmigration"
	"github.com/onebox-faas/faas/pkg/apid/projectselection"
	"github.com/onebox-faas/faas/pkg/apid/projectsetup"
	"github.com/onebox-faas/faas/pkg/apid/registrycreds"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/apid/serviceadditions"
	"github.com/onebox-faas/faas/pkg/apid/trafficproblem"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/featurehints"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/sourcecontext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// planTokenWire is the JSON shape baked into the plan token. The
// apply handler decodes this; mismatched account_id is a forgery
// signal and aborts with 403. Hash is the SHA-256 of the uploaded
// source bytes (hex). TS is informational — the hash is the load-
// bearing field.
type planTokenWire struct {
	Selection        *projectselection.Filters `json:"selection,omitempty"`
	SafeReleaseID    string                    `json:"safe_release_id,omitempty"`
	PublicAppsDomain string                    `json:"public_apps_domain,omitempty"`
	AppSlugs         map[string]string         `json:"app_slugs,omitempty"`
	// LocalImages binds the services `deploy --local-images` supplies from
	// local Docker (ADR-20261130140000).
	LocalImages []string `json:"local_images,omitempty"`
	Migration   bool     `json:"migration,omitempty"`
	// Adopt is `deploy --project --adopt` (ADR-20261219113705 slice 3).
	Adopt     bool   `json:"adopt,omitempty"`
	Hash      string `json:"hash"`
	AccountID string `json:"account_id"`
	// OrgID binds a company-project scan to its organization, so a plan
	// reviewed in one context never applies in another (ADR-20261113090000).
	OrgID                  string `json:"org_id,omitempty"`
	Slug                   string `json:"slug"`
	RepoFullName           string `json:"repo_full_name,omitempty"`
	ProductionBranch       string `json:"production_branch,omitempty"`
	InstallID              int64  `json:"install_id,omitempty"`
	NoTriggers             bool   `json:"no_triggers,omitempty"`
	PlatformTenantRequired *bool  `json:"platform_tenant_required,omitempty"`
	Environment            string `json:"environment,omitempty"`
	ConfigHash             string `json:"config_hash,omitempty"`
	TSUnix                 int64  `json:"ts_unix"`
}

// scanPlanRequest is the parsed multipart body for both /scan and
// /apply. The handler builds this from the multipart stream before
// dispatching to the scan service.
type scanPlanRequest struct {
	MigrationContractCommand string
	ReleaseConfig            json.RawMessage
	SafeRelease              *api.ProjectSafeRelease
	RetryTargets             map[string]string
	AppSlugs                 map[string]string
	// AppSlugPrefix is `deploy --project --prefix`: new apps are named
	// <prefix><service>, replacing a Compose x-gregale-slug-prefix.
	AppSlugPrefix string
	// LocalImages maps each service `deploy --local-images` supplies from
	// local Docker to its staged upload ID; a scan sends empty IDs
	// (ADR-20261130140000).
	LocalImages map[string]string
	// ImagePins maps each image workload whose Compose image is a tag to the
	// digest the CLI pinned it to, for an atomic release
	// (ADR-20261019120004 amendment 1).
	ImagePins map[string]api.ProjectImagePin
	// RegistryCredentials are the credentials `deploy --docker-config`
	// read for the project's image services (ADR-20261205140000): the
	// scan checks pulls with them, the apply also stores them on the
	// project. Never logged.
	RegistryCredentials []api.PutAppRegistryCredentialRequest
	Migration           bool
	// Adopt is `deploy --project --adopt`: a new service whose name one of
	// the caller's standalone apps holds moves that app into the project
	// (ADR-20261219113705 slice 3). AdoptSet: the client sent the field, so
	// it understands adoption and a collision without Adopt refuses the plan;
	// other clients (the dashboard, older CLIs) keep the suffixed name.
	Adopt        bool
	AdoptSet     bool
	SourcePath   string // spool path after validateAndSpool + extractTarGzToDir
	SourceSHA256 string // hex digest of the original compressed bytes
	// ScanDir is the extracted source tree. Cleaned up by scanService's
	// defer (task #19 fix; pre-fix was "cleaned up by caller" but no
	// caller ever removed it, so every successful scan leaked the dir).
	ScanDir      string
	ProjectSlug  string
	RepoFullName string
	ProdBranch   string
	InstallID    int64
	Only         map[string]bool // ADR-050: allowlist filter on scan
	// Exclude is the ADR-124 inverse-allowlist. Slugs in Exclude
	// are filtered out of filteredW *before* reconcile runs on the
	// apply path so the operator choice cannot be overridden by a
	// stale scan filter. Same case-insensitive name match rule as
	// Only. intersect(Only, Exclude) is rejected pre-scan with
	// code="exclude_only_overlap".
	Exclude map[string]bool
	// PersistExclude (ADR-124 follow-up #3, PR-B commit 5) is the
	// write-side complement to Exclude. When true on a successful
	// apply path, the apply handler calls
	// CreateDeploymentScopeExclusion per excluded slug, recording
	// the operator's "I excluded this for the long haul" intent.
	// Default false. The scan path accepts and ignores.
	PersistExclude bool
	// NoTriggers makes trigger declarations observational only for this
	// scan/apply pair. It is bound into the plan token so apply cannot change
	// the suppression decision made during preview.
	NoTriggers             bool
	PlatformTenantRequired *bool
	Environment            string            // registered project environment; resolved to deployment scope
	ApprovalToken          string            // exact-plan approval credential for protected applies
	Secrets                map[string]string // apply-only; sealed before any build admission
	InitialSecrets         api.ProjectInitialSecrets
	// OverrideFreeze releases frozen apps anyway, audited
	// (ADR-20261019071733).
	OverrideFreeze string
}

func validProjectRepoFullName(repo string) bool {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, part := range parts {
		for _, r := range part {
			if r != '-' && r != '_' && r != '.' &&
				(r < 'a' || r > 'z') && (r < 'A' || r > 'Z') &&
				(r < '0' || r > '9') {
				return false
			}
		}
	}
	return true
}

// scanPlanResponse is the body returned by the scan service and
// the apply service. Marshaled to JSON for both the /scan and
// /apply responses so the CLI can pass --json through verbatim.
//
// Workloads and Managed are the *api DTOs (not the reposcan
// types) so the wire shape is consistent with the OpenAPI spec
// and the SDK/test decoders. reposcan.Tier is a typed int; the
// DTO's Tier is a string — using the DTO here is what makes
// `plan.workloads[i].tier` serialize as "compose" instead of
// `8`. The conversion lives in toPlanWorkload below.
type scanPlanResponse struct {
	SafeRelease           *api.ProjectSafeRelease `json:"safe_release,omitempty"`
	ProjectSlug           string                  `json:"project_slug"`
	RepoFullName          string                  `json:"repo_full_name,omitempty"`
	Environment           string                  `json:"environment,omitempty"`
	EnvironmentProtected  bool                    `json:"environment_protected,omitempty"`
	EnvironmentConfigHash string                  `json:"environment_config_hash,omitempty"`
	ScanSource            state.ProjectScanSource `json:"scan_source"`
	Tier                  string                  `json:"tier"`
	Workloads             []api.PlanWorkload      `json:"workloads"`
	Managed               []api.PlanManaged       `json:"managed"`
	Crons                 []planCron              `json:"crons"`
	AsyncRoutes           []api.PlanAsyncRoute    `json:"async_routes,omitempty"`
	WorkloadNames         map[string]string       `json:"-"` // app slug to repository identity for audit
	// CronNames parallels Crons: when /apply runs, the apply handler
	// uses CronNames[i] to look up the freshly inserted app_id from
	// insertedApps (matched by WorkloadName). Not exposed
	// on /scan responses because the scan handler doesn't need it.
	CronNames         []string                   `json:"-"`
	Warnings          []string                   `json:"warnings,omitempty"`
	FeatureHints      []api.FeatureHint          `json:"feature_hints,omitempty"`
	DetectionWarnings []api.PlanDetectionWarning `json:"detection_warnings,omitempty"`
	ObservedApps      int                        `json:"observed_apps"`
	ObservedCrons     int                        `json:"observed_crons"`
	LimitApps         int                        `json:"limit_apps"`
	LimitCrons        int                        `json:"limit_crons"`
	CanApply          bool                       `json:"can_apply"`
	NotAllowed        bool                       `json:"crons_not_allowed,omitempty"`
	// ADR-124 can_apply rescue signal. PreExclude is the gate
	// evaluated on the full scan (result.Workloads, pre-`--only`/
	// pre-`--exclude`); Rescued is the diff between pre and post
	// — true when --exclude flipped a blocked gate to allowed.
	// Reasons is the human-readable failure list for the post-
	// exclude state; the dashboard renders it verbatim in the
	// gate card so the operator sees why a still-blocked gate
	// is blocked.
	CanApplyPreExclude   bool     `json:"can_apply_pre_exclude,omitempty"`
	GateRescuedByExclude bool     `json:"gate_rescued_by_exclude,omitempty"`
	CanApplyReasons      []string `json:"can_apply_reasons,omitempty"`
	PlanToken            string   `json:"plan_token"`
	// PersistExclude (ADR-124 follow-up #3, PR-B commit 5) is the
	// operator's write-side intent captured from the multipart
	// persist_exclude field. The scan path accepts and ignores it;
	// the apply path uses it to decide whether to call
	// CreateDeploymentScopeExclusion per excluded slug on a
	// successful apply. Internal — not serialized to JSON
	// (consumers see the effect via PersistedExclusions on the
	// response when the persisted set carries forward, and via
	// audit log rows of kind=project.scope.excluded).
	PersistExclude bool `json:"-"`
	// SourceSHA256 is retained internally so apply-time audit rows can
	// carry the same source identity as the scan. It is never exposed
	// on the wire.
	SourceSHA256 string `json:"-"`
	// ADR-124 blast-radius partition. WillDeploy + Unaffected
	// enumerate the scan-workload existence against every non-deleted
	// app in the account keyed by (RootDir, Name). Skipped is the
	// operator --exclude subset of WillDeploy (Stage 4). Removed is
	// the destructive subset reconcile will SoftDeleteAppCascade:
	// preview stamps it from partition.Removed (project-scoped),
	// apply stamps it from removedSlugs (the canonical reconcile
	// engine result). The two paths must agree on the set; see
	// computeAffectedPartition for the partition rule.
	WillDeploy []api.PlanAffectedApp `json:"will_deploy,omitempty"`
	Unaffected []api.PlanAffectedApp `json:"unaffected,omitempty"`
	Skipped    []api.PlanAffectedApp `json:"skipped,omitempty"`
	Removed    []string              `json:"removed,omitempty"`
	// PersistedExclusions (ADR-124 follow-up #3) mirrors the
	// persisted --exclude set the apply path folded in from
	// deployment_scope_exclusions. Empty on preview; non-empty on
	// apply when the operator's persisted intent took effect.
	PersistedExclusions []string `json:"persisted_exclusions,omitempty"`
	// StalePersistedExclusions (code-review fix #2) is the subset
	// of PersistedExclusions whose slug no longer exists in the
	// current scan. We do NOT add these to req.Exclude — that
	// would trip exclude_unknown_slug (400) and lock the
	// operator out of subsequent deploys until they run
	// `gregale deployments exclude clear --slug=...`. Surfacing
	// the stale set lets the dashboard render a "persisted
	// exclusion ignored (workload no longer in repo)" badge
	// instead. The janitor at PurgeOrphanedScopeExclusions
	// reaps these rows past the 90-day retention window.
	StalePersistedExclusions []string `json:"stale_persisted_exclusions,omitempty"`
}

// toPlanWorkload translates a reposcan.Workload into the wire-
// shape DTO. The only non-trivial field is Tier: reposcan.Tier is
// a typed int (1/3/5/8) and the wire shape is the .String()
// representation ("single"/"convention"/"workspace"/"compose"/
// "unknown"), matching the OpenAPI PlanWorkload.tier enum.
func toPlanWorkload(w reposcan.Workload) api.PlanWorkload { return reposcan.PlanWorkload(w) }

func toPlanDetectionWarnings(warnings []reposcan.DetectionWarning) []api.PlanDetectionWarning {
	if len(warnings) == 0 {
		return nil
	}
	out := make([]api.PlanDetectionWarning, 0, len(warnings))
	for _, warning := range warnings {
		out = append(out, api.PlanDetectionWarning{
			Workload: warning.Workload,
			Detector: warning.Detector,
			Marker:   warning.Marker,
			Priority: int(warning.Priority),
			Outcome:  warning.Outcome,
			Reason:   warning.Reason,
		})
	}
	return out
}

// affectedPartition is the ADR-124 blast-radius projection over the
// scan workload set vs the account's existing app rows. PlanWorkload
// already carries (RootDir, Name) in the carrier, but the partition
// surface lives in api.PlanAffectedApp so the wire DTO can carry
// Action + ID + ExistingRootDir.
//
// Removed is the destructive subset reconcile will
// SoftDeleteAppCascade on apply. Project-scoped (projectID parameter)
// so a multi-project account doesn't see its other projects' apps
// in the destructive preview. The preview and apply paths produce
// the same Removed set because both honor (RootDir, Name) +
// --exclude + project scope — pkg/reconcile.diff.workloadDiff is
// the canonical implementation; computeAffectedPartition mirrors
// it for the wire projection so the operator sees what will
// actually be deleted before clicking Apply.
type affectedPartition struct {
	WillDeploy []api.PlanAffectedApp
	Unaffected []api.PlanAffectedApp
	// Skipped is the operator --exclude subset of scan workloads.
	// Visible on the dashboard as "excluded by operator". Action
	// is always "noop" — the apply path skips these entirely.
	Skipped []api.PlanAffectedApp
	// Removed is the destructive subset (project-scoped). Action
	// vocabulary "remove" is not stamped here — the wire shape is
	// []string per ADR-124 §1; the dashboard renders the same
	// shape. See TestPlanResponse_RemovedShape for the pin.
	Removed []string
}

// computeAffectedPartition partitions the post-`--only` filtered scan
// workloads vs the account's existing app rows. Existing apps are
// loaded via s.store.ListApps(ctx, acct.ID); the projection is
// O(len(filteredW) + len(existing)) and the result is keyed
// consistently with pkg/reconcile.diff.workloadDiff so the wire and
// the apply engine do not diverge.
//
// allScanWl is the unfiltered result.Workloads (post-`--only`, but
// pre-`--exclude`) — Skipped needs every excluded workload even
// when it would have been dropped by filteredW. exclude is the
// case-insensitive set from scanPlanRequest.Exclude; an empty map
// produces no Skipped rows.
//
// Action vocabulary (ADR-124):
//
//	"create" — scan workload, no existing app.
//	"update" — scan workload, existing app matches (RootDir, Name).
//	"noop"   — either (a) existing app, no scan workload, OR (b)
//	           operator --exclude hit (Skipped, surfaced separately).
//	"remove" — surfaced on the Removed []string slice (preview and
//	           apply paths agree on the set; see type comment above).
//
// projectID is the unique ID of the project being previewed. Empty
// (brand-new project, not yet inserted) makes the Removed loop a
// no-op because no existing app can have a matching ProjectID.
func computeAffectedPartition(
	filteredW []reposcan.Workload,
	allScanWl []reposcan.Workload,
	existingApps []state.App,
	exclude map[string]bool,
	projectID string,
) affectedPartition {
	idx := make(map[string]state.App, len(existingApps))
	projectApps := make([]state.App, 0, len(existingApps))
	for _, a := range existingApps {
		if projectID != "" && a.ProjectID == projectID && a.PreviewOfSlug == "" {
			idx[a.WorkloadName] = a
			projectApps = append(projectApps, a)
		}
	}
	// A renamed service updates its previous name's app (ADR-20261029090000),
	// matching reconcile's diff, so the plan shows neither a remove nor a
	// create for it.
	renamed := reconcile.RenamedWorkloads(allScanWl, projectApps)
	for previous, current := range renamed {
		idx[current] = idx[previous]
		delete(idx, previous)
	}
	// scanNames is keyed on durable workload identity. RootDir can change
	// between applies without turning the workload into a remove/create pair.
	// Built early (before Skipped + Unaffected + Removed loops) so
	// the dual-view Skipped branch below can skip apps that ARE in
	// the scan set; the Skipped row from the workload branch already
	// covers those (avoids a duplicate Skipped entry for the same
	// slug).
	scanNames := make(map[string]struct{}, len(allScanWl))
	for _, w := range allScanWl {
		scanNames[w.Name] = struct{}{}
	}
	for previous := range renamed {
		scanNames[previous] = struct{}{}
	}
	// WillDeploy: filteredW (no excluded) → create or update. Order
	// preserved so the i-alignment with respWorkloads stays intact.
	will := make([]api.PlanAffectedApp, 0, len(filteredW))
	for _, w := range filteredW {
		row := api.PlanAffectedApp{Slug: reconcile.AppSlug(w), Action: "create"}
		if a, ok := idx[w.Name]; ok {
			row.Action = "update"
			row.Slug = a.Slug
			row.ID = a.ID
			if a.RootDir != w.RootDir {
				row.ExistingRootDir = a.RootDir
			}
		}
		will = append(will, row)
	}
	// Skipped: every scan workload (filteredW or dropped by --only)
	// whose lowercased name is in exclude, plus every existing app
	// in the account whose slug is in exclude but who is NOT in the
	// scan set (dual-view: the operator's --exclude intent applies
	// to BOTH a scan workload and a stale app row — see
	// TestScanPartition_ExcludedExistingAppDualView for the pin).
	// Order preserved: scan workloads first, then existing-app
	// rows, then sorted by Slug for determinism.
	skip := make([]api.PlanAffectedApp, 0)
	if len(exclude) > 0 {
		for _, w := range allScanWl {
			if !workloadMatchesSelectors(exclude, w) {
				continue
			}
			row := api.PlanAffectedApp{Slug: reconcile.AppSlug(w), Action: "noop"}
			if a, ok := idx[w.Name]; ok {
				row.ID = a.ID
				if a.RootDir != w.RootDir {
					row.ExistingRootDir = a.RootDir
				}
			}
			skip = append(skip, row)
		}
		// Add excluded existing apps not in the scan set — these
		// are apps whose workload was removed from the repo (or
		// renamed) but the operator still wants the --exclude
		// contract honored (no soft-delete on apply). Without
		// this branch the dashboard's Skipped column would be
		// empty for the dual-view case.
		seen := make(map[string]bool, len(skip))
		for _, s := range skip {
			seen[s.Slug] = true
		}
		for _, a := range existingApps {
			if !appMatchesSelectors(exclude, a) {
				continue
			}
			if seen[a.Slug] {
				continue
			}
			if _, hit := scanNames[a.WorkloadName]; hit {
				continue
			}
			skip = append(skip, api.PlanAffectedApp{
				Slug:            a.Slug,
				ID:              a.ID,
				Action:          "noop",
				ExistingRootDir: a.RootDir,
			})
			seen[a.Slug] = true
		}
	}
	// Unaffected: existing apps whose (RootDir, Name) is not in any
	// scan workload. The "no scan workload" check is across allScanWl
	// (post-`--only`) so an excluded update doesn't shift an app from
	// Unaffected to Skipped — it stays in Skipped only. scanNames was
	// built above the Skipped loop (shared with the dual-view branch).
	unaff := make([]api.PlanAffectedApp, 0, len(existingApps))
	for _, a := range existingApps {
		if a.ProjectID == projectID {
			if _, hit := scanNames[a.WorkloadName]; hit {
				continue
			}
		}
		unaff = append(unaff, api.PlanAffectedApp{
			Slug:            a.Slug,
			ID:              a.ID,
			Action:          "noop",
			ExistingRootDir: a.RootDir,
		})
	}
	// Removed (ADR-124 PR-followup gap #1): the destructive subset
	// reconcile will SoftDeleteAppCascade on apply. Three filters:
	//
	//  1. ProjectID == projectID — multi-project accounts must
	//     not see their other projects' apps in the destructive
	//     preview. Unaffected stays account-scoped (blast-radius
	//     view); Removed is project-scoped (the destructive view).
	//     Empty projectID (no project_slug on the request, brand-
	//     new project not yet inserted) makes the loop a no-op
	//     because no existing app can have a matching ProjectID.
	//  2. WorkloadName is absent from scanNames — matching apps are
	//     updated even when RootDir moved. Mirrors
	//     pkg/reconcile.diff.workloadDiff:106-115 (the `removes`
	//     loop).
	//  3. WorkloadName NOT in exclude — operator wants this app
	//     left alone, not soft-deleted. Without this filter, an
	//     excluded existing app would silently appear in Removed
	//     and be soft-deleted on apply despite the operator's
	//     --exclude intent.
	//
	// Stable order (alphabetical) matches the CLI's
	// printAffectedText sort and the dashboard's ApplyResult
	// banner order, so all three surfaces render the same set
	// the same way.
	removed := make([]string, 0)
	if projectID != "" {
		for _, a := range existingApps {
			if a.ProjectID != projectID || a.PreviewOfSlug != "" {
				continue
			}
			// Exclude by either slug OR workload name — the
			// operator's --exclude maps to the app slug (the
			// operator-visible wire name), while the
			// reconcile-engine diff keys off workload_name.
			// Apps where Slug != WorkloadName (rare, but
			// legitimate — see the dual-view test
			// TestScanPartition_ExcludedExistingAppDualView)
			// must honour the exclude contract on BOTH fields.
			// Mirrors the Skipped dual-view filter above.
			if appMatchesSelectors(exclude, a) {
				continue
			}
			if _, hit := scanNames[a.WorkloadName]; hit {
				continue
			}
			// Reconcile keeps an app that was added to the project and
			// that no source has named yet.
			if reconcile.JoinedOutsideSource(a) {
				continue
			}
			removed = append(removed, a.Slug)
		}
		sort.Strings(removed)
	}
	return affectedPartition{
		WillDeploy: will,
		Unaffected: unaff,
		Skipped:    skip,
		Removed:    removed,
	}
}

func workloadMatchesSelectors(selectors map[string]bool, workload reposcan.Workload) bool {
	return reconcile.WorkloadMatchesSelectors(selectors, workload)
}

func appMatchesSelectors(selectors map[string]bool, app state.App) bool {
	return reconcile.AppMatchesSelectors(selectors, app)
}

func validateWorkloadSelectors(kind string, selectors map[string]bool, workloads []reposcan.Workload, requireKnown bool) *api.Problem {
	for selector := range selectors {
		var roots []string
		for _, workload := range workloads {
			if workloadMatchesSelectors(map[string]bool{selector: true}, workload) {
				roots = append(roots, workload.RootDir)
			}
		}
		sort.Strings(roots)
		if len(roots) > 1 {
			return api.NewProblem(http.StatusBadRequest, "workload_selector_ambiguous",
				kind+" selector matches more than one workload",
				fmt.Sprintf("selector %q matches roots: %s; use a repository-relative root", selector, strings.Join(roots, ", ")))
		}
		if requireKnown && len(roots) == 0 {
			return api.NewProblem(http.StatusBadRequest, kind+"_unknown_slug",
				kind+" selector is not a workload in this commit", fmt.Sprintf("unknown: %s", selector))
		}
	}
	return nil
}

// scopeGenericRootWorkload prevents unrelated single-workload projects from
// all claiming the account-wide "app" or Procfile "web" slug. Explicit
// service identities and every multi-workload topology remain unchanged.
func scopeGenericRootWorkload(result *reposcan.Result, projectSlug string) {
	if result == nil || len(result.Workloads) != 1 || result.Workloads[0].RootDir != "" {
		return
	}
	workload := &result.Workloads[0]
	rootFloor := workload.Source == "root-floor" && workload.Name == "app"
	genericProcfile := workload.DetectedBy.Detector == "procfile" && workload.Name == "web"
	if rootFloor || genericProcfile {
		workload.Name = projectSlug
	}
}

// auditEmitterAs is the minimal *auditor surface needed to emit
// per-row audit events at preview time. Defined as an interface so
// the helper is unit-testable without standing up a real pgxpool
// (the audit_async_test pattern). *auditor (cmd/apid/audit.go:315)
// already satisfies this signature; the production wiring is
// unchanged.
type auditEmitterAs interface {
	EmitAs(ctx context.Context, actor, kind string, accountID *string, data map[string]any)
}

// emitSkippedAuditRows emits one project.workload.skipped row per
// partition.Skipped entry. It is intentionally called only after a
// successful apply; scan previews must remain side-effect free.
// Rows carry app allocation names. names retains repository workload identities
// when an allocation differs, including for excluded services not yet created.
func emitSkippedAuditRows(
	ctx context.Context,
	auditor auditEmitterAs,
	actor string,
	accountID string,
	projectID string,
	sourceSHA string,
	rows []api.PlanAffectedApp,
	names ...map[string]string,
) {
	for _, row := range rows {
		name := row.Slug
		if len(names) > 0 && names[0][row.Slug] != "" {
			name = names[0][row.Slug]
		}
		emitWorkloadSkippedRow(ctx, auditor, actor, accountID, projectID, row.ID, name, sourceSHA)
	}
}

// emitWorkloadSkippedRow fires one project.workload.skipped row per
// operator --exclude entry. It is called from the successful apply
// path after the project and reconcile mutations have completed.
//
// sourceSHA is the SHA-256 of the uploaded source tarball (req.
// SourceSHA256) — a stable identifier the audit-events table can
// group on with the deploy/apply rows.
//
// Tests pass a stub auditEmitterAs; production wiring uses *auditor.
// nil-receiver safe (mirrors cmd/apid/audit.go:316-317).
func emitWorkloadSkippedRow(
	ctx context.Context,
	auditor auditEmitterAs,
	actor string,
	accountID string,
	projectID string,
	appID string,
	workloadName string,
	sourceSHA string,
) {
	if auditor == nil {
		return
	}
	acctID := accountID
	data := map[string]any{
		"project_id":    projectID,
		"app_id":        appID,
		"workload_name": workloadName,
		"reason":        "unchanged via exclude",
		"commit_sha":    sourceSHA,
	}
	auditor.EmitAs(ctx, actor, reconcile.KindWorkloadSkipped, &acctID, data)
}

// emitPersistedExcludedAuditRows fires one project.scope.excluded
// audit row per slug carried forward from the persisted
// deployment_scope_exclusions table (code-review fix #5). It is
// called only after a successful apply, so the event references the
// persisted project and the app snapshot when one is available.
func emitPersistedExcludedAuditRows(
	ctx context.Context,
	auditor auditEmitterAs,
	actor string,
	accountID string,
	projectID string,
	sourceSHA string,
	slugs []string,
	appIDs map[string]string,
) {
	if auditor == nil || len(slugs) == 0 {
		return
	}
	for _, slug := range slugs {
		acctID := accountID
		data := map[string]any{
			"project_id":    projectID,
			"workload_name": slug,
			"reason":        "persisted",
			"commit_sha":    sourceSHA,
		}
		if appID := appIDs[strings.ToLower(slug)]; appID != "" {
			data["app_id"] = appID
		}
		auditor.EmitAs(ctx, actor, reconcile.KindProjectScopeExcluded, &acctID, data)
	}
}

// unboundDatastoreKeys lists each selected service's key that points at the
// Compose datastore m and stays unset in the plan ("api.REDIS_URL").
func unboundDatastoreKeys(env reposcan.ComposeEnv, workloads []reposcan.Workload, planned []api.PlanWorkload, m reposcan.Managed) []string {
	unset := make(map[string]bool)
	for _, w := range planned {
		for _, key := range w.UnsetEnvKeys {
			unset[strings.ToLower(w.Name)+"."+key] = true
		}
	}
	var out []string
	for _, consumer := range projectsetup.ManagedConsumers(env, workloads, m.Name, m.EnvHint) {
		if unset[strings.ToLower(consumer.Workload)+"."+consumer.EnvKey] {
			out = append(out, consumer.Workload+"."+consumer.EnvKey)
		}
	}
	return out
}

// toPlanManaged translates a reposcan.Managed into the wire-shape
// DTO. Pure field copy — the reposcan and DTO fields align
// one-to-one; this helper exists so the carrier conversion is
// symmetrical with toPlanWorkload and stays at one call site if
// either side grows new fields.
func toPlanManaged(m reposcan.Managed) api.PlanManaged {
	return api.PlanManaged{
		Name:    m.Name,
		Kind:    m.Kind,
		EnvHint: m.EnvHint,
		Source:  m.Source,
		Image:   m.Image,
	}
}

func evaluateProjectedQuotaGate(
	desiredCrons []planCron,
	limits api.Limits,
	projectedApps int,
	projectedCrons int,
) (canApply bool, notAllowed bool, reasons []string, cronCount int) {
	cronCount = len(desiredCrons)
	perWorkload := make(map[string]int)
	for _, cron := range desiredCrons {
		perWorkload[cron.WorkloadName]++
	}
	workloadNames := make([]string, 0, len(perWorkload))
	for workloadName := range perWorkload {
		workloadNames = append(workloadNames, workloadName)
	}
	sort.Strings(workloadNames)
	for _, workloadName := range workloadNames {
		workloadCronCount := perWorkload[workloadName]
		if limits.CronLimitPerApp > 0 && workloadCronCount > limits.CronLimitPerApp {
			reasons = append(reasons, fmt.Sprintf(
				"crons over per-app limit for %s: %d > %d",
				workloadName, workloadCronCount, limits.CronLimitPerApp,
			))
		}
	}
	for _, cron := range desiredCrons {
		if state.CheckCronFrequency(limits, cron.Schedule) != nil {
			reasons = append(reasons, fmt.Sprintf(
				"cron %q on %s runs more often than the plan allows (at most %d an hour)",
				cron.Schedule, cron.WorkloadName, limits.CronMaxRunsPerHour))
		}
	}
	canApply = len(reasons) == 0
	if projectedApps > limits.DeployedApps {
		canApply = false
		reasons = append(reasons, fmt.Sprintf(
			"apps over plan limit: %d > %d", projectedApps, limits.DeployedApps))
	}
	if projectedCrons > 0 && limits.CronLimitPerAccount == 0 {
		canApply = false
		notAllowed = true
		reasons = append(reasons, "crons not allowed on this plan")
	}
	if projectedCrons > limits.CronLimitPerAccount {
		canApply = false
		reasons = append(reasons, fmt.Sprintf(
			"crons over plan limit: %d > %d", projectedCrons, limits.CronLimitPerAccount))
	}
	return
}

// tooFrequentCronProblem is the 402 for the first project cron that fires
// more often than the plan allows (ADR-20261130160000), or nil.
func tooFrequentCronProblem(plan api.Plan, limits api.Limits, crons []planCron) *api.Problem {
	for _, cron := range crons {
		if problem := state.CronFrequencyProblem(plan, limits, cron.Schedule); problem != nil {
			return problem
		}
	}
	return nil
}

func projectedAppCount(observed int, partition affectedPartition) int {
	projected := observed - len(partition.Removed)
	for _, app := range partition.WillDeploy {
		if app.Action == "create" {
			projected++
		}
	}
	return projected
}

func validateScannedSchedules(workloads []reposcan.Workload) error {
	for _, workload := range workloads {
		seen := make(map[string]struct{})
		for _, schedule := range workload.CronSchedules() {
			if err := cronexpr.Validate(schedule.Expression); err != nil {
				return fmt.Errorf("workload %q schedule %q: %w", workload.Name, schedule.Expression, err)
			}
			if _, duplicate := seen[schedule.Expression]; duplicate {
				return fmt.Errorf("workload %q declares duplicate schedule %q", workload.Name, schedule.Expression)
			}
			seen[schedule.Expression] = struct{}{}
		}
	}
	return nil
}

// gateRescueReason maps the templated reason strings
// evaluateQuotaGate emits to a closed-set vocabulary the
// apid_plan_gate_rescued_by_exclude_total counter
// (pkg/wire/metrics.go::PlanGateRescuedByExclude) labels
// with. Cardinality is bounded: 4 plans × 3 reasons = 12
// series (pre-instantiated). The "unknown" bucket catches any
// future reason string so the metric doesn't drift; today
// evaluateQuotaGate emits exactly the three prefixes handled
// here. Multi-reason rescue plans are bucketed by their
// FIRST reason — a future enhancement could surface
// one-bucket-per-reason via a histogram, but the per-bucket
// counts today are enough to triage which gate type the
// rescue pattern is most often saving operators from.
func gateRescueReason(reasons []string) string {
	if len(reasons) == 0 {
		return "unknown"
	}
	r := reasons[0]
	switch {
	case strings.HasPrefix(r, "apps over plan limit:"):
		return "apps_over_limit"
	case strings.HasPrefix(r, "crons over plan limit:"), strings.HasPrefix(r, "crons over per-app limit"):
		return "crons_over_limit"
	case r == "crons not allowed on this plan":
		return "crons_not_allowed"
	default:
		return "unknown"
	}
}

// emitGateRescueMetric increments the apid_plan_gate_rescued_by_exclude_total
// counter for the (plan, reason) bucket the gateRescueReason classifier
// produced. ops may be nil (unit tests that don't wire metrics); the
// nil-safe accessor inside pkg/wire returns nil and the Inc() is
// skipped. Extracted into a helper so the helper imports the wire
// type — the call site at the gateRescuedByExclude block does not
// need to reference pkg/wire directly (the field s.ops already
// carries a *wire.OpsMetrics that we never see in scan_service's
// local lexical scope).
func emitGateRescueMetric(ops *wire.OpsMetrics, plan string, reasons []string) {
	if ops == nil {
		return
	}
	if c := ops.PlanGateRescuedByExclude(plan, gateRescueReason(reasons)); c != nil {
		c.Inc()
	}
}

// planCron is the cron shape returned by the scan service. We keep
// it distinct from state.Cron (which carries AppID + CreatedAt)
// because at scan time there's no AppID yet — apply resolves the
// name→ID map by inserting apps first.
type planCron struct {
	WorkloadName string `json:"workload_name"`
	Schedule     string `json:"schedule"`
	Path         string `json:"path"`
	Enabled      bool   `json:"enabled"`
	// Timezone is the zone the source declares (a CronJob's timeZone); empty
	// keeps the cron's current zone, UTC for a new one.
	Timezone string `json:"timezone,omitempty"`
}

func projectWorkloadCrons(workloads []reposcan.Workload) []planCron {
	crons := make([]planCron, 0)
	for _, workload := range workloads {
		for _, schedule := range workload.CronSchedules() {
			crons = append(crons, planCron{
				WorkloadName: workload.Name,
				Schedule:     schedule.Expression,
				Path:         "/",
				Enabled:      schedule.Enabled,
				Timezone:     schedule.Timezone,
			})
		}
	}
	return crons
}

// reconcileProductionEnvironment reports the environment names that deploy to
// the project's production scope, where unchanged apps already serve.
func reconcileProductionEnvironment(environment string) bool {
	switch strings.TrimSpace(environment) {
	case "", "default", "production":
		return true
	}
	return false
}

type liveDeploymentForScopeStore interface {
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
}

type productionRedeployStore interface {
	liveDeploymentForScopeStore
	LatestDeployment(ctx context.Context, appID string) (state.Deployment, error)
}

// productionAppsWithoutRelease returns selected production apps the reconcile
// left unchanged that serve nothing and have nothing on the way: no live
// release, and a latest deployment that ended (failed, cancelled) or never
// existed. Re-running the deploy after a failed first boot otherwise reported
// them "unchanged; its live release keeps serving" and queued nothing, and
// without a source change nothing ever rebuilt them (2026-11-15 agent eval:
// three retail services stayed down across retries). An app with a
// deployment still in flight is left to it.
//
// It also returns apps whose newest production deployment failed while an
// older release keeps serving. The reconcile records a workload's source hash
// before its build runs, so after that failure the same source compared equal
// and `deploy --project --only <svc>` reported the service "unchanged" while
// the old (broken) release served; only `release retry` recovered it (boa
// multi-service deploy, 2026-11-21). The checkout's source is what the deploy
// asks for, and it is not the one serving.
func productionAppsWithoutRelease(ctx context.Context, store productionRedeployStore, selected []state.App, added, changed []state.App) ([]state.App, error) {
	candidates, err := environmentAppsWithoutLiveDeployment(ctx, store, selected, state.DefaultEnvScope, added, changed)
	if err != nil {
		return nil, err
	}
	behind, err := productionAppsBehindFailedDeployment(ctx, store, selected, candidates, added, changed)
	if err != nil {
		return nil, err
	}
	out := behind
	for _, app := range candidates {
		latest, err := store.LatestDeployment(ctx, app.ID)
		switch {
		case errors.Is(err, state.ErrNotFound) || errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return nil, fmt.Errorf("latest deployment for %s: %w", app.Slug, err)
		case !latest.Status.IsTerminal():
			continue
		}
		out = append(out, app)
	}
	return out, nil
}

// productionAppsBehindFailedDeployment returns selected apps, not already
// queued or without a live release, whose live production release is older
// than a failed production deployment.
func productionAppsBehindFailedDeployment(ctx context.Context, store productionRedeployStore, selected, withoutRelease, added, changed []state.App) ([]state.App, error) {
	skip := make(map[string]bool, len(withoutRelease)+len(added)+len(changed))
	for _, group := range [][]state.App{withoutRelease, added, changed} {
		for _, app := range group {
			skip[app.ID] = true
		}
	}
	var out []state.App
	for _, app := range selected {
		if skip[app.ID] {
			continue
		}
		live, err := store.LiveDeploymentForScope(ctx, app.ID, state.DefaultEnvScope)
		if errors.Is(err, state.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("live deployment for %s: %w", app.Slug, err)
		}
		latest, err := store.LatestDeployment(ctx, app.ID)
		if errors.Is(err, state.ErrNotFound) || errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("latest deployment for %s: %w", app.Slug, err)
		}
		if latest.ID == live.ID || latest.Status != state.DeployFailed || !sameDeploymentScope(latest.Scope, live.Scope) {
			continue
		}
		out = append(out, app)
	}
	return out, nil
}

func sameDeploymentScope(a, b string) bool {
	norm := func(scope string) string {
		if strings.TrimSpace(scope) == "" {
			return state.DefaultEnvScope
		}
		return strings.TrimSpace(scope)
	}
	return norm(a) == norm(b)
}

// environmentAppsWithoutLiveDeployment returns selected apps that the
// reconcile left unchanged but that have never been deployed to environment.
// Builds were enqueued only for added or changed app rows, so a cloned
// environment's first deploy queued nothing and the CLI reported every build
// as failed (production-us hunt #9, `env create staging` then
// `deploy --project --environment staging`).
func environmentAppsWithoutLiveDeployment(ctx context.Context, store liveDeploymentForScopeStore, selected []state.App, environment string, added, changed []state.App) ([]state.App, error) {
	queued := make(map[string]bool, len(added)+len(changed))
	for _, app := range added {
		queued[app.ID] = true
	}
	for _, app := range changed {
		queued[app.ID] = true
	}
	var out []state.App
	for _, app := range selected {
		if queued[app.ID] {
			continue
		}
		if _, err := store.LiveDeploymentForScope(ctx, app.ID, environment); err == nil {
			continue
		} else if !errors.Is(err, state.ErrNotFound) && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("live deployment for %s in %s: %w", app.Slug, environment, err)
		}
		out = append(out, app)
	}
	return out, nil
}

// appliedBuild is an alias for api.AppliedBuild so the local code
// can name the wire type without importing pkg/api in every helper
// signature. Both the response field type and this alias are
// identical; the local type is a transitional convenience.
type appliedBuild = api.AppliedBuild

func (s *server) applyBuildsForAddedChangedOrdered(
	ctx context.Context, r *http.Request, acct state.Account, project state.Project,
	scanDir string, workloads []reposcan.Workload, managed []reposcan.Managed, added, changed []state.App,
	environment, overrideFreeze string,
	noTriggers bool, cronPlans map[string]projectDeploymentCronPlan,
	references ...[]reposcan.Workload,
) []appliedBuild {
	tracker := deploystaging.ProjectSubmissionFromContext(ctx)
	safe := tracker != nil && tracker.Receipt.Apply.SafeRelease != nil
	if safe {
		environment = "production"
	}
	var deployGroup string
	if !safe && reconcileProductionEnvironment(environment) {
		deployGroup = uuid.NewString()
		if tracker != nil {
			deployGroup = uuid.MustParse(tracker.Receipt.AttemptID).String()
		}
	}
	if environment == "production" && !safe {
		environment = state.DefaultEnvScope
	}
	workloadByName := make(map[string]reposcan.Workload, len(workloads))
	for _, workload := range workloads {
		workloadByName[strings.ToLower(workload.Name)] = workload
	}
	touched := make([]state.App, 0, len(added)+len(changed))
	touched = append(touched, added...)
	touched = append(touched, changed...)
	if order, orderErr := reposcan.DependencyOrder(workloads, managed, references...); orderErr == nil {
		touched = orderAppsByWorkload(touched, order)
	}
	if tracker != nil {
		if err := tracker.Select(ctx, project, touched); err != nil {
			out := make([]appliedBuild, 0, len(touched))
			for _, app := range touched {
				out = append(out, appliedBuild{Slug: app.Slug, AppID: app.ID, Error: "project submission selection could not be recorded"})
			}
			return out
		}
	}
	out := make([]appliedBuild, 0, len(touched))
	selected, accepted := reconcile.ProjectDeploymentSelection(touched), make(map[string]bool, len(touched))
	// The whole selection deploys or none of it: a budget that runs out
	// part-way left the project on mixed releases.
	rateShortfall, rateReserved := s.reserveProjectDeployRate(ctx, acct, len(touched), timeNow().UTC())
	// service:<name> build contexts wait for the build of the service whose
	// image they read (ADR-20261209221722).
	imagePins := buildimagepins.New(s.store, acct.ID, project.ID, environment, touched)
	for _, app := range touched {
		res := appliedBuild{Slug: app.Slug, AppID: app.ID}
		if rateShortfall != "" {
			res.Error = rateShortfall
			out = append(out, res)
			continue
		}
		if blocker := reconcile.ProjectDependencyAdmissionBlocker(app, selected, accepted); blocker != "" {
			res.Error = blocker
			out = append(out, res)
			continue
		}
		// Project apply admits builds through consumeAccountDeployRate
		// directly, so it skipped the account gate admitAccountDeploy
		// applies to every other deploy path (spec §4.7: past_due and
		// later cannot deploy).
		if !acct.MayDeploy() {
			res.Error = acct.DeployBlockedProblem().Detail
			out = append(out, res)
			continue
		}
		if prob := s.releaseFreezeProblem(r, acct, app, environment, overrideFreeze); prob != nil {
			res.Error = prob.Detail
			out = append(out, res)
			continue
		}
		// A project apply releases each app without a canary, atomic or not,
		// so an app requiring approvals is refused like an immediate deploy
		// (ADR-20261020085706 amendment 1).
		if prob := s.releaseApprovalCanaryProblem(ctx, app, &api.CreateDeploymentRequest{Scope: environment}); prob != nil {
			res.Error = prob.Detail
			out = append(out, res)
			continue
		}
		// New services install their pinned company intent before staging or
		// consuming deploy rate. The ordinary deployment fence still applies.
		var standardError string
		app, standardError = s.prepareProjectApplicationStandard(ctx, app)
		if standardError != "" {
			res.Error = standardError
			out = append(out, res)
			continue
		}
		if !reconcileProductionEnvironment(environment) {
			var err error
			app, err = state.ResolveAppForEnvironment(ctx, s.store, app, environment)
			if err != nil {
				res.Error = "environment workload settings could not be loaded"
				out = append(out, res)
				continue
			}
		}
		cronPlan, managedCrons := cronPlans[app.ID]
		if managedCrons && cronPlan.err != nil {
			res.Error = "cron planning failed (server logs carry the detail)"
			s.log.Warn("apid: project cron planning failed", "app_id", app.ID, "err", cronPlan.err)
			out = append(out, res)
			continue
		}
		if managedCrons && cronPlan.plan.Reuse != nil {
			if tracker != nil {
				_, err := s.store.(state.DeploymentSubmissionStore).AttachDeploymentSubmission(ctx, app.ID, state.ProjectWorkloadAttempt(tracker.Receipt.AttemptID, app.ID), cronPlan.plan.Reuse.ID)
				if err != nil {
					res.Error = "reused deployment acceptance could not be recorded"
					out = append(out, res)
					continue
				}
			}
			res.DeploymentID, res.BuildID = cronPlan.plan.Reuse.ID, cronPlan.plan.Reuse.BuildID
			imagePins.Record(app, res.DeploymentID)
			res.Configuration = s.readProjectDeploymentConfiguration(ctx, acct.ID, res.DeploymentID)
			accepted[strings.ToLower(app.WorkloadName)] = true
			out = append(out, res)
			continue
		}
		workload := workloadByName[strings.ToLower(app.WorkloadName)]
		// A local image workload deploys its upload below; a registry image
		// workload deploys the digest its Compose reference or tag pin names
		// (ADR-20261019120004 amendment 1).
		safeImage := safe && workload.Image != "" && projectLocalImageUpload(ctx, projectAppServiceName(app)) == ""
		if safeImage {
			release := tracker.Receipt.Apply.SafeRelease
			image, err := reconcile.PinnedProjectReleaseImage(app, workload, workloads, reconcile.NewProjectReleaseSources(nil, release.ImagePins), release.ReleaseCommand != nil, release.Worker != nil)
			if err != nil {
				res.Error = err.Error()
				out = append(out, res)
				continue
			}
			// Keep the reviewed digest on this candidate copy only. The
			// organization admission path may have reloaded app settings.
			app.Manifest.ProjectImage = image
			if prob := enforceSignatureGate(ctx, s, acct, app, &api.CreateDeploymentRequest{Image: app.Manifest.ProjectImage}); prob != nil {
				res.Error = prob.Detail
				out = append(out, res)
				continue
			}
			if prob := s.enforceSecurityPostureGate(ctx, app); prob != nil {
				res.Error = prob.Detail
				out = append(out, res)
				continue
			}
		}
		kind := state.DeploymentKindTarball
		if app.Manifest.BuildDockerfile != "" {
			kind = state.DeploymentKindDockerfile
		}
		// Stage the per-workload tarball. Failure here (e.g. the
		// RootDir doesn't exist in the extracted tree — a reposcan
		// bug) is logged and recorded; the apply continues for the
		// other apps.
		// sourceApp is the app as the staged archive sees it: a Compose
		// build context is staged as the archive root (H10-25).
		sourceApp := app
		composeContext := composeDockerBuildContext(scanDir, workload, app)
		// A release-phase-off installation keeps ignoring a build
		// context's Procfile, as before it counted: honoring it there would
		// refuse redeploys of projects that deployed fine.
		var buildContext composeReleaseContext
		if composeContext {
			if !s.releasePhaseOff {
				buildContext = composeReleaseContext{root: app.RootDir, archiveNarrowed: true}
			}
			sourceApp.RootDir = ""
		}
		staged, bytes, stageErr := s.stageApplyTarball(ctx, scanDir, acct.ID, project.ID, app, composeContext)
		if stageErr != nil {
			// Surface a generic message on the wire — the
			// full error (which includes operator paths
			// like the spool root) goes to slog only. The
			// dashboard renders this string in the apply
			// response, and we don't want to leak server
			// layout to the customer.
			s.log.Warn("apid: apply stage tarball failed", "app_id", app.ID, "slug", app.Slug, "project_id", project.ID, "err", stageErr)
			res.Error = "stage failed (server logs carry the detail)"
			out = append(out, res)
			continue
		}
		if detail := stagedContextsOverLimit(app, bytes, acct.Plan); detail != "" {
			_ = os.Remove(staged)
			res.Error = detail
			out = append(out, res)
			continue
		}
		// Each workload gets the accept-time stateless check a single-app
		// deploy gets (ADR-20261026152731). Presence of the Dockerfile is
		// the builder's call here, so only its contents are checked.
		if prob := scanForAppStatefulShapeAtRoot(staged, false, sourceApp.RootDir, app.Manifest.BuildDockerfile, app); prob != nil {
			_ = os.Remove(staged)
			res.Error = prob.Detail
			out = append(out, res)
			continue
		}
		// A service `deploy --local-images` supplies deploys its staged image
		// instead of building or pulling (ADR-20261130140000). The staged
		// source above still carries its gregale.yaml and release command.
		var localImage projectLocalImage
		if uploadID := projectLocalImageUpload(ctx, projectAppServiceName(app)); uploadID != "" {
			var refusal string
			if localImage, refusal = s.acceptProjectLocalImage(ctx, acct, project, app, uploadID); refusal != "" {
				_ = os.Remove(staged)
				res.Error = refusal
				out = append(out, res)
				continue
			}
			// Held until the apply returns: a service the apply skips
			// after this point leaves its upload open for a retry.
			defer localImage.release()
		}
		rate, rateErr := state.AccountDeployRateSnapshot{Allowed: true}, error(nil)
		if !rateReserved {
			rate, rateErr = s.consumeAccountDeployRate(ctx, acct, timeNow().UTC())
		}
		if rateErr != nil {
			_ = os.Remove(staged)
			s.log.Warn("apid: apply deploy-rate admission failed", "app_id", app.ID, "account_id", acct.ID, "err", rateErr)
			res.Error = "deploy admission failed (server logs carry the detail)"
			out = append(out, res)
			continue
		}
		if !rate.Allowed {
			_ = os.Remove(staged)
			res.Error = fmt.Sprintf("deploy rate limit reached; window resets at %s", rate.WindowResetsAt.UTC().Format(time.RFC3339))
			out = append(out, res)
			continue
		}
		manifest, manifestProblem := loadProjectSourceManifest(staged, sourceApp, acct.Plan, s.manifestAgents(acct, sourceApp.OrgID))
		if manifestProblem != nil {
			_ = os.Remove(staged)
			res.Error = "operation or release declaration invalid"
			s.log.Warn("apid: apply manifest invalid", "app_id", app.ID, "project_id", project.ID, "detail", logsanitize.Field(manifestProblem.Detail))
			out = append(out, res)
			continue
		}
		if safe && workload.Image != "" && manifest != nil {
			_ = os.Remove(staged)
			res.Error = api.AtomicImageSourceManifestMessage
			out = append(out, res)
			continue
		}
		operationDefinitions := sourceOperationSpecs(manifest)
		// The workload's own gregale.yaml declares its workflows (ADR-081),
		// exactly as on a single-app deploy of the same directory.
		var workflowDefinitions []api.WorkflowSpec
		if manifest != nil {
			workflowDefinitions = manifest.Workflows
		}
		// The service's own gregale.yaml release.command (or Procfile
		// release: in its own directory) applies as on a single-app deploy
		// unless another service builds from the same directory
		// (ADR-20261019120007 amendment 1).
		releaseCommand, releaseProblem := projectWorkloadReleaseCommand(staged, workloads, workload, sourceApp, buildContext, manifest)
		if releaseProblem != nil {
			_ = os.Remove(staged)
			res.Error = "release declaration invalid (server logs carry the detail)"
			if releaseProblem.Status == http.StatusUnprocessableEntity {
				res.Error = "release declaration invalid: " + releaseProblem.Detail
			}
			s.log.Warn("apid: apply release command invalid", "app_id", app.ID, "project_id", project.ID, "detail", releaseProblem.Detail)
			out = append(out, res)
			continue
		}
		if s.releasePhaseOff && len(releaseCommand.command) > 0 {
			_ = os.Remove(staged)
			res.Error = releasePhaseOffProblem().Detail
			out = append(out, res)
			continue
		}
		// A service's own gregale.yaml settings (lifecycle hooks, restart
		// policy, timeouts, scaling, retries) apply as on a single-app deploy
		// of its directory (ADR-20261104221217). They apply before the
		// deployment row exists, so imaged bakes the hooks into it.
		settings := sourceRefManifestStaged{accountID: acct.ID, appID: app.ID}
		if manifest != nil {
			// The settings writes are guarded by the deployment they were
			// read against, as on the single-app and GitHub paths; without
			// the baseline every guarded write of an app that had deployed
			// conflicted, and the service's settings were rejected.
			baseline, baselineErr := s.store.LatestDeployment(ctx, app.ID)
			if baselineErr != nil && !errors.Is(baselineErr, state.ErrNotFound) {
				_ = os.Remove(staged)
				res.Error = "gregale.yaml settings rejected: could not read deployment before manifest settings"
				out = append(out, res)
				continue
			}
			settings.baselineDeploymentID = baseline.ID
			if problem := s.applySourceManifestSettings(ctx, acct, app, manifest, environment, &settings); problem != nil {
				_ = os.Remove(staged)
				if rbErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), settings); rbErr != nil {
					s.log.Warn("apid: roll back project service settings", "app_id", app.ID, "err", rbErr)
				}
				res.Error = "gregale.yaml settings rejected: " + problem.Detail
				out = append(out, res)
				continue
			}
			if settings.lifecycleChanged || settings.scalingChanged || settings.retryPolicyChanged {
				// Later manifest writes (the source checkpoint) start from
				// the app as it is now, not as it was before the settings.
				if reloaded, err := s.store.AppByID(ctx, app.ID); err == nil {
					app = reloaded
				}
			}
		}
		var capture sourceRefManifestStaged
		if !noTriggers && (app.Manifest.ProjectImage == "" || localImage.uploadID != "") {
			var problem *api.Problem
			capture, problem = s.prepareSourcePostgresChanges(ctx, acct, app, manifest, environment)
			if problem != nil {
				_ = os.Remove(staged)
				if rbErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), settings); rbErr != nil {
					s.log.Warn("apid: roll back project service settings", "app_id", app.ID, "err", rbErr)
				}
				res.Error = "Postgres Changes declaration rejected: " + problem.Detail
				out = append(out, res)
				continue
			}
			if capture.postgresChanges != nil && capture.postgresChanges.PutPostgresChangesRequest != nil {
				capture.postgresChanges.OwnerEnv = manifest.PostgresChanges.ConnectionURLEnv
			}
		}
		if card, problem := manifestAgentCard(manifest); problem != nil {
			_ = os.Remove(staged)
			if rbErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), settings); rbErr != nil {
				s.log.Warn("apid: roll back project service settings", "app_id", app.ID, "err", rbErr)
			}
			res.Error = "agent card rejected: " + problem.Detail
			out = append(out, res)
			continue
		} else {
			capture.agentCard = card
		}
		// Enqueue via the shared helper. The helper does CreateDeployment
		// + build.log spool + UpdateDeploymentStatus(building) + CreateBuild
		// + NotifyBuildQueued + (optional) NotifyDeploymentChanged for
		// the prior row. Source="tarball" keeps the build_queued
		// payload's kind field aligned with the deployment's kind.
		deployCtx := ctx
		if tracker != nil {
			attempt := state.ProjectWorkloadAttempt(tracker.Receipt.AttemptID, app.ID)
			deployCtx = state.ContextWithDeploymentSubmission(ctx, attempt)
			if safe && tracker.Receipt.Apply.SafeRelease.Worker != nil && tracker.Receipt.Apply.SafeRelease.Worker.AppID == app.ID {
				deployCtx = state.ContextWithProjectReleaseWorkerAttempt(deployCtx, tracker.Receipt.AttemptID)
			}
			if safe && tracker.Receipt.Apply.SafeRelease.Configuration != nil {
				deployCtx = state.ContextWithProjectReleaseConfigurationAttempt(deployCtx, tracker.Receipt.AttemptID)
			}
			if managedCrons {
				cronPlan.plan.Request.SessionID = attempt
			}
		}
		if managedCrons {
			if err := s.prepareProjectDeploymentCrons(ctx, acct, app.ID, cronPlan); err != nil {
				_ = os.Remove(staged)
				res.Error = "cron preparation failed (server logs carry the detail)"
				s.log.Warn("apid: project cron preparation failed", "app_id", app.ID, "err", err)
				out = append(out, res)
				continue
			}
			deployCtx = state.ContextWithDeploymentSubmission(ctx, cronPlan.plan.Request.SessionID)
		}
		if safe && (!safeProjectCommandMatches(tracker.Receipt.Apply.SafeRelease, app.ID, releaseCommand) || len(operationDefinitions) > 0) {
			res.Error = "release command differs from the atomic plan, or operation changes are unsupported"
			_ = os.Remove(staged)
			out = append(out, res)
			continue
		}
		operationID := ""
		var buildDependencies []state.DeploymentDependencyPin
		if run := projectmigration.FromContext(ctx); run != nil {
			operationID = run.OperationID(app.ID)
			buildDependencies = run.BuildDependencies(app.ID)
		}
		pins, refusal, pinErr := imagePins.Pins(ctx, app)
		if refusal != "" || pinErr != nil {
			_ = os.Remove(staged)
			if rbErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), settings); rbErr != nil {
				s.log.Warn("apid: roll back project service settings", "app_id", app.ID, "err", rbErr)
			}
			res.Error = refusal
			if pinErr != nil {
				s.log.Warn("apid: pin service build contexts", "app_id", app.ID, "err", pinErr)
				res.Error = "service build contexts could not be resolved (server logs carry the detail)"
			}
			out = append(out, res)
			continue
		}
		buildDependencies = append(buildDependencies, pins...)
		settled, agentProblem := settleAgentsOnlyApp(ctx, s.store, app, manifest)
		var agents agentPins
		if agentProblem == nil {
			app = settled
			agents, agentProblem = s.deploymentAgents(ctx, acct, app, environment, manifest)
		}
		if agentProblem != nil {
			_ = os.Remove(staged)
			if rbErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), settings); rbErr != nil {
				s.log.Warn("apid: roll back project service settings", "app_id", app.ID, "err", rbErr)
			}
			res.Error = agentProblem.Detail
			out = append(out, res)
			continue
		}
		readinessCheck, livenessCheck := projectReadinessOverrides(app.Manifest, acct.Plan)
		enqParams := apidsource.EnqueueParams{
			PrepareBuild:              s.prepareSourceBuild(acct, app, capture),
			ProjectDeployGroupID:      deployGroup,
			TrafficPercentExplicit:    safe,
			OperationID:               operationID,
			BuildDependencies:         buildDependencies,
			OperationDefinitions:      operationDefinitions,
			OperationAdmissionEnabled: s.operation.OperationDefinitionsAdmission(app.AccountID, app.ID, environment, operationDefinitions),
			AppID:                     app.ID,
			Kind:                      kind,
			ImageRef:                  app.Manifest.ProjectImage,
			ImagePort:                 app.Manifest.ProjectImagePort,
			ImageCommand:              app.Manifest.ProjectImageCommand,
			ImageHealthcheck:          app.Manifest.ProjectImageHealthcheck,
			OverrideHealthcheck:       readinessCheck,
			OverrideLivenessProbe:     livenessCheck,
			ImageProcess:              app.Manifest.ProjectImageProcess,
			FullRootfsAllowAuto:       api.FullRootfsAllowAutoDefault[acct.Plan],
			SourcePath:                staged,
			SourceBytes:               bytes,
			SourceRoot:                sourceApp.RootDir,
			Scope:                     environment,
			DockerfilePath:            app.Manifest.BuildDockerfile,
			DockerfileBuild:           app.Manifest.DockerfileBuild,
			FunctionRuntime:           functionRuntimeForApp(app),
			LogSpool:                  spoolRoot(),
			Log:                       s.log,
			// MEDIUM review #2 (PR #992): stamp the four
			// actor columns on every scan-and-apply
			// deployment. Without these, every
			// customer-triggered project apply lands in
			// deployments with deployed_by_user_id=NULL
			// and deployed_from_ip=NULL — the SOC 2
			// CC7.2 audit question "who deployed v3 at
			// 14:32?" has no answer for this entire
			// surface. routeKindForRequest + ClientIP
			// are the same single source of truth used by
			// every other HTTP-routed deploy path.
			ActorUserID:         actorAccount(r, acct).ID,
			ActorVia:            routeKindForRequest(r),
			ActorFromIP:         middleware.ClientIP(r),
			ReleaseCommand:      releaseCommand.command,
			ReleaseCommandShell: releaseCommand.shell,
			ServiceRollout:      !safe && app.Manifest.ExecutionMode == api.ExecutionModeService,
			Workflows:           marshalWorkflowDefinitions(workflowDefinitions),
			AgentVersions:       agents.versions,
			AgentTeams:          agents.teams,
		}
		// A project apply into production gets the same default canary and
		// first-wake rollback as a single-app deploy (ADR-1446 amendment 1).
		// An atomic project release stages dark and cuts every app over
		// together, so it keeps its own coordinated rollout.
		if !safe {
			release.ApplyDefaultToEnqueue(ctx, s.store, s.log, app, acct.Plan, environment, &enqParams)
		}
		if localImage.uploadID != "" {
			useProjectLocalImage(&enqParams, localImage)
		}
		var enqRes apidsource.EnqueueResult
		var enqErr error
		if p := enqueueIngressProblem(ctx, s.store, s.log, app, environment, enqParams); p != nil {
			enqErr = p
			_ = os.Remove(staged)
		} else {
			enqRes, enqErr = apidsource.Enqueue(deployCtx, s.store, s.notif, enqParams)
		}
		if app.Manifest.ProjectImage != "" || localImage.uploadID != "" {
			_ = os.Remove(staged)
		}
		if enqErr != nil {
			if managedCrons {
				cancel := cronPlan.plan.Request
				cancel.Operation = "cancel"
				_, cancelErr := s.store.(state.DeploymentCronStagingStore).ApplyDeploymentCronStaging(context.WithoutCancel(ctx), app.ID, state.DeploymentCronStagingParams{AccountID: acct.ID, Request: cancel})
				if cancelErr != nil {
					s.log.Warn("apid: cancel rejected project cron intent", "app_id", app.ID, "err", cancelErr)
				}
			}
			// Same wire/server split as the stage branch
			// above: surface a generic message to the
			// customer, log the full error (which can carry
			// pgx field names, row IDs, spool paths) to
			// slog only.
			if rbErr := s.rollbackSourceRefManifest(context.WithoutCancel(ctx), settings); rbErr != nil {
				s.log.Warn("apid: roll back project service settings", "app_id", app.ID, "err", rbErr)
			}
			s.log.Warn("apid: apply enqueue build failed", "app_id", app.ID, "slug", app.Slug, "project_id", project.ID, "err", enqErr)
			res.Error = projectApplyEnqueueError(r, enqErr)
			out = append(out, res)
			continue
		}
		res.DeploymentID = enqRes.DeploymentID
		imagePins.Record(app, enqRes.DeploymentID)
		if capture.postgresChanges != nil && capture.postgresChanges.OwnerEnv != "" {
			res.PostgresChanges = &api.ProjectPostgresChangesInstall{
				OwnerEnv: capture.postgresChanges.OwnerEnv,
				Request:  *capture.postgresChanges.PutPostgresChangesRequest,
			}
		}
		if localImage.uploadID != "" {
			s.recordProjectLocalImage(ctx, app, localImage, enqRes.DeploymentID, enqRes.BuildID)
		}
		if managedCrons {
			res.Configuration = s.readProjectDeploymentConfiguration(ctx, acct.ID, res.DeploymentID)
		}
		accepted[strings.ToLower(app.WorkloadName)] = true
		res.BuildID = enqRes.BuildID
		// Enqueue is the acceptance boundary for the source. Checkpoint the
		// per-workload digest only after the deployment and build rows exist;
		// failed staging/admission/enqueue attempts therefore remain retryable.
		if workload, ok := workloadByName[strings.ToLower(app.WorkloadName)]; ok && !safe && reconcileProductionEnvironment(environment) {
			manifest := app.Manifest
			manifest.ProjectSourceSHA256 = workload.SourceSHA256
			if _, checkpointErr := s.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{Manifest: &manifest}); checkpointErr != nil {
				s.log.Warn("apid: checkpoint accepted project source failed", "app_id", app.ID, "project_id", project.ID, "err", checkpointErr)
				res.Error = "build accepted but source checkpoint failed; a reapply is safe"
			}
		}
		out = append(out, res)
	}
	if tracker != nil {
		tracker.Complete(out)
	}
	return out
}

// composeDockerBuildContext reports whether app.RootDir is a Compose service's
// Docker build context (ADR-1288). Workspace and convention Dockerfiles keep
// the repository context so they can COPY root lockfiles (ADR-144), but
// Compose declares the context explicitly: with the repository as context,
// `build: ./web` plus `COPY server.js .` failed with "/server.js: not found"
// on prod (H10-25). The rule is per workload: a Dockerfile workload that the
// scanner found beside the Compose file, not in it, keeps the repository even
// though the project's scan source is compose. Only a Dockerfile build
// changes; a context the builder detects from language markers keeps the
// repository for workspace lockfiles.
func composeDockerBuildContext(scanDir string, workload reposcan.Workload, app state.App) bool {
	if workload.DetectedBy.Detector != reposcan.DetectorCompose || app.Manifest.ProjectImage != "" {
		return false
	}
	root, err := sourcecontext.EffectiveRoot(app.RootDir)
	if err != nil || root == sourcecontext.DefaultRoot {
		return false
	}
	dockerfile := app.Manifest.BuildDockerfile
	if dockerfile == "" {
		dockerfile = "Dockerfile"
	}
	info, err := fs.Stat(os.DirFS(scanDir), path.Join(root, dockerfile))
	return err == nil && info.Mode().IsRegular()
}

// orderAppsByWorkload keeps build enqueueing aligned with the Compose graph.
// Reconcile has already validated the graph; the fallback preserves the
// caller's order if a future scan source bypasses that validation.
func orderAppsByWorkload(apps []state.App, order []string) []state.App {
	if len(apps) < 2 || len(order) == 0 {
		return apps
	}
	position := make(map[string]int, len(order))
	for i, name := range order {
		position[strings.ToLower(name)] = i
	}
	sort.SliceStable(apps, func(i, j int) bool {
		pi, okI := position[strings.ToLower(apps[i].WorkloadName)]
		pj, okJ := position[strings.ToLower(apps[j].WorkloadName)]
		if !okI {
			pi = len(order)
		}
		if !okJ {
			pj = len(order)
		}
		return pi < pj
	})
	return apps
}

// stageApplyTarball writes a repository-preserving tarball under
// <FAAS_SPOOL_ROOT>/projects/<accountID>/<projectID>/<appID>-<attempt>.tar.gz
// and returns (path, bytes, error). The deployment's SourceRoot selects
// app.RootDir inside that archive, so workspace manifests, lockfiles, and
// sibling packages remain available to the builder. The dir layout keys on
// (account, project, app, attempt) so a later apply cannot overwrite source
// while an earlier build is still queued or copying its drive.
//
// The walk is delegated to githubd.RepackageRepositoryTree — the same
// gzip-tar encoder githubd uses for push-triggered builds. The full
// extracted tree is retained for every workload; SourceRoot carries the
// effective build context separately.
//
// composeContext stages only app.RootDir, rebased to the archive root:
// Compose resolves `build: ./web` with ./web as the Docker build context, so
// the service's Dockerfile copies its files relative to that directory.
func (s *server) stageApplyTarball(
	ctx context.Context, scanDir, accountID, projectID string, app state.App, composeContext bool,
) (string, int64, error) {
	dir := filepath.Join(spoolRoot(), "projects", accountID, projectID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, fmt.Errorf("create spool dir: %w", err)
	}
	dst := filepath.Join(dir, app.ID+"-"+uuid.NewString()+".tar.gz")
	if err := githubd.ValidateRootDir(os.DirFS(scanDir), app.RootDir); err != nil {
		return "", 0, fmt.Errorf("validate source root: %w", err)
	}
	repackage := func() error { return githubd.RepackageRepositoryTree(ctx, os.DirFS(scanDir), dst) }
	if composeContext {
		// Local build.additional_contexts travel with the narrowed context
		// (ADR-20261209090000).
		contexts := app.Manifest.DockerfileBuild.LocalContextDirs()
		repackage = func() error {
			return githubd.RepackageRootTreeWithContexts(ctx, os.DirFS(scanDir), app.RootDir, contexts, dst)
		}
	}
	if err := repackage(); err != nil {
		_ = os.Remove(dst)
		return "", 0, fmt.Errorf("repackage: %w", err)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		return "", 0, fmt.Errorf("stat staged: %w", err)
	}
	return dst, fi.Size(), nil
}

// scanService runs the pipeline end-to-end:
//
//	multipart parse → spool+validate → extract → scan
//	  → filter --only → derive scan_source → compute can_apply
//	  → mint plan_token
//
// `apply` is true for POST /v1/projects, false for POST /v1/projects/scan.
// When apply=true, the function ALSO creates the projects row + runs
// pkg/reconcile.Service, returning the reconcile Result via the
// third/fourth slots. When apply=false, the caller renders the
// response as JSON.
//
// Returns (response, project, added, changed, removedSlugs, builds, problem).
// project/added/changed/removedSlugs/builds are valid only when
// problem == nil and apply==true, with one exception: a problem raised
// after reconcile committed still returns project and added (the app
// rows that now exist), so the caller can send kind=created for them.
//
// added is the post-insert state.App slice for newly-created apps;
// changed is the post-update slice for workloads whose RootDir /
// WorkloadName / StartCommand drifted. removedSlugs carries the slugs
// of workloads that the scan dropped from the project — the handler
// uses these to soft-delete the corresponding crons (issue: a cron
// for a removed workload previously 500'd because the slug→ID map
// had no entry; PR-GH.6 fixes that by walking removedSlugs).
// builds is the per-workload (deployment_id, build_id) results from
// the apply-time build enqueue loop; the handler renders them in the
// apply response.
func (s *server) scanService(
	r *http.Request, acct state.Account,
	planToken string, apply bool,
) (*scanPlanResponse, state.Project, []state.App, []state.App, []string, []appliedBuild, *api.Problem) {
	limits := api.MustLimitsFor(acct.Plan)
	req, prob := parseScanMultipart(r, acct, limits)
	if prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	defer func() { _ = os.Remove(req.SourcePath); _ = os.RemoveAll(req.ScanDir) }()
	noTriggers := req.NoTriggers || !reconcileProductionEnvironment(req.Environment)
	if prob := projectaccess.ValidateScan(r, s.store, acct, req.ProjectSlug); prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	if prob := s.sharedScanInstallationProblem(r, req.InstallID); prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	if prob := s.prepareSafeProjectRelease(r, acct, req, apply); prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	if apply {
		if prob := s.prepareProjectRetry(r, acct, req); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		if len(req.RetryTargets) > 0 {
			r = r.WithContext(state.ContextWithDeploymentRetry(r.Context(), req.RetryTargets))
		}
		if prob := s.beginProjectSubmission(r.Context(), req); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		if tracker := deploystaging.ProjectSubmissionFromContext(r.Context()); tracker != nil {
			defer s.finishProjectSubmission(r.Context(), tracker)
		}
	}
	if len(req.Secrets) > 0 {
		if prob := projectDeploySecretsPermission(r, apply); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
	}
	if prob := s.validateProjectDeploymentEnvironment(r.Context(), acct, req.ProjectSlug, req.Environment); prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	environmentProtected, prob := s.projectDeploymentEnvironmentProtection(r.Context(), acct, req.ProjectSlug, req.Environment)
	if prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	environmentConfigHash, prob := s.projectDeploymentEnvironmentConfigHash(r.Context(), acct, req.ProjectSlug, req.Environment)
	if prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	if apply && environmentProtected {
		if planToken == "" || req.ApprovalToken == "" {
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalRequired,
				"Protected environment approval required", "approve the exact plan before applying to this protected environment")
		}
	}
	// Preview and apply share the same persisted exclusion set. Keep explicit
	// filters separate: persisted exclusions take precedence over --only without
	// erasing its intent or turning it into an unrestricted selection.
	var persistedSlugs []string
	explicitExcludes := maps.Clone(req.Exclude)
	if proj, projErr := s.store.ProjectBySlug(r.Context(), acct.ID, req.ProjectSlug); projErr == nil {
		persisted, lookupErr := s.store.LookupDeploymentScopeExclusions(r.Context(), acct.ID, proj.ID)
		if lookupErr != nil {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not load persisted project exclusions")
		}
		if len(persisted) > 0 {
			if req.Exclude == nil {
				req.Exclude = make(map[string]bool, len(persisted))
			}
			for _, e := range persisted {
				lname := strings.ToLower(e.Slug)
				req.Exclude[lname] = true
				persistedSlugs = append(persistedSlugs, lname)
			}
		}
	} else if !errors.Is(projErr, state.ErrNotFound) {
		return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not inspect persisted project selection")
	}
	// ADR-124: --only and --exclude are inverse filters and cannot
	// share a slug. Reject the request pre-scan with a 409 and a
	// stable code so the CLI / dashboard can branch on it without
	// guessing. Sorted output keeps the message deterministic.
	if len(explicitExcludes) > 0 && len(req.Only) > 0 {
		var clash []string
		for slug := range req.Only {
			if explicitExcludes[slug] {
				clash = append(clash, slug)
			}
		}
		if len(clash) > 0 {
			sort.Strings(clash)
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
				http.StatusConflict, "exclude_only_overlap",
				"workload is in both --only and --exclude",
				fmt.Sprintf("duplicate: %s", strings.Join(clash, ", ")))
		}
	}

	// If a plan_token was passed (apply path), validate it BEFORE
	// running the scan. Mismatch -> 409 plan_token_stale. This
	// short-circuits the scan only when the hash matches; on a
	// miss we re-scan (the caller asked for this bytes-blob, not
	// the cached plan) and continue.
	var pt planTokenWire
	if planToken != "" {
		b, decErr := base64.StdEncoding.DecodeString(planToken)
		if decErr == nil {
			_ = json.Unmarshal(b, &pt)
		}
		if pt.AccountID != acct.ID || pt.OrgID != projectaccess.OrganizationID(r.Context()) || pt.Hash != req.SourceSHA256 {
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(http.StatusConflict,
				"plan_token_stale",
				"plan_token does not match uploaded source",
				"re-run scan and apply in one flow")
		}
		if req.SafeRelease == nil || !req.SafeRelease.AddServices {
			if pt.SafeReleaseID != safeProjectReleaseID(req.SafeRelease) {
				return nil, state.Project{}, nil, nil, nil, nil, api.ErrValidation("safe release baseline changed after scan")
			}
		}
		// Older multipart clients know only the plan token. Omission reuses
		// its reviewed allocations; an explicitly different map is stale.
		if req.AppSlugs == nil {
			req.AppSlugs = maps.Clone(pt.AppSlugs)
		}
		// The CLI sends adopt on the scan; the token carries it to apply.
		req.Adopt = req.Adopt || pt.Adopt
		if pt.Slug != req.ProjectSlug || pt.RepoFullName != req.RepoFullName ||
			pt.ProductionBranch != req.ProdBranch || pt.InstallID != req.InstallID ||
			pt.NoTriggers != req.NoTriggers || pt.Environment != req.Environment ||
			pt.Migration != req.Migration || pt.Adopt != req.Adopt || !maps.Equal(pt.AppSlugs, req.AppSlugs) ||
			!slices.Equal(pt.LocalImages, localImageNames(req.LocalImages)) ||
			pt.ConfigHash != environmentConfigHash || !samePlatformTenantPolicy(pt.PlatformTenantRequired, req.PlatformTenantRequired) {
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(http.StatusConflict,
				"plan_token_stale", "plan_token does not match project binding",
				"re-run scan and apply with the same repository, installation, and production branch")
		}
	}

	scanOpts := s.projectScanOptions(acct)
	scanOpts.ImageListening = s.imageListening
	result, scanErr := reposcan.ScanWithOptions(os.DirFS(req.ScanDir), scanOpts)
	if scanErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
			http.StatusBadRequest, api.CodeSourceInvalid,
			"Scan failed", scanErr.Error())
	}
	acctApps, listErr := projectaccess.Apps(r.Context(), s.store, acct.ID)
	if listErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "list apps for project scan",
			"Gregale could not load your apps for this project scan.",
			"Retry the scan in a moment; if it continues, contact support.", listErr)
	}
	// The organization a project this scan creates belongs to: the company's,
	// or the personal one the account's own apps carry.
	ownerOrgID := projectaccess.OrganizationID(r.Context())
	if _, shared := projectaccess.From(r.Context()); shared {
		acctApps = projectaccess.FilterScanApps(r.Context(), acctApps)
	} else {
		acctApps, listErr = appaccess.VisibleApps(r, s.store, actorAccount(r, acct), acctApps)
		if listErr != nil {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not filter project scan resources")
		}
		personal := acctApps[:0]
		for _, app := range acctApps {
			if app.OrgID == "" {
				personal = append(personal, app)
				continue
			}
			org, err := s.store.OrgByID(r.Context(), app.OrgID)
			if err != nil {
				return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not load project scan ownership")
			}
			if org.Personal {
				personal = append(personal, app)
				if app.AccountID == acct.ID {
					ownerOrgID = org.ID
				}
			}
		}
		acctApps = personal
	}
	var projectID string
	if proj, projErr := s.store.ProjectBySlug(r.Context(), acct.ID, req.ProjectSlug); projErr == nil {
		projectID = proj.ID
		if apply && req.ProdBranch != "" && proj.ProductionBranch != "" && req.ProdBranch != proj.ProductionBranch {
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
				http.StatusConflict, "prod_branch_mismatch",
				"Production branch does not match the existing project",
				fmt.Sprintf("project uses %q; request supplied %q", proj.ProductionBranch, req.ProdBranch))
		}
	} else if !errors.Is(projErr, state.ErrNotFound) {
		return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "load project for workload admission",
			"Gregale could not load this project's settings.",
			"Retry the scan in a moment; if it continues, contact support.", projErr)
	}

	if req.Migration {
		projectsetup.PreserveLegacyMigrationService(result.Workloads, acctApps, projectID, req.ProjectSlug, req.Only)
	}
	preserveNames := req.Migration
	for _, app := range acctApps {
		if projectID != "" && app.ProjectID == projectID && app.PreviewOfSlug == "" {
			for _, w := range result.Workloads {
				if app.WorkloadName == w.Name {
					preserveNames = true
				}
			}
		}
	}
	if !preserveNames {
		scopeGenericRootWorkload(&result, req.ProjectSlug)
	}
	reposcan.ApplySlugPrefix(result.Workloads, req.AppSlugPrefix)
	appSlugs, slugProblem := projectsetup.AppSlugs(result.Workloads, acctApps, projectID, req.ProjectSlug, req.AppSlugs, req.Migration)
	if slugProblem != nil {
		return nil, state.Project{}, nil, nil, nil, nil, slugProblem
	}
	projectsetup.SetAppSlugs(result.Workloads, appSlugs)
	adoptions, adoptProblem := resolveProjectAdoptions(req, result.Workloads, acctApps, acct.ID, ownerOrgID, appSlugs)
	if adoptProblem == nil && req.Adopt && !req.Migration && projectID == "" {
		adoptProblem = projectapps.UnmatchedAdoptionProblem(req.ProjectSlug, result.Workloads, acctApps, acct.ID, ownerOrgID, adoptions)
	}
	if adoptProblem == nil {
		adoptProblem = s.checkProjectAdoptions(r, acct, state.Project{ID: projectID, AccountID: acct.ID, OrgID: ownerOrgID, Slug: req.ProjectSlug}, req.RepoFullName, adoptions)
	}
	if adoptProblem != nil {
		return nil, state.Project{}, nil, nil, nil, nil, adoptProblem
	}
	projectsetup.SetAppSlugs(result.Workloads, appSlugs)
	allocated, allocErr := reconcile.AllocateAppSlugs(r.Context(), s.store.AppBySlugIncludingDeleted, result.Workloads, acctApps, acct.ID, projectID, req.ProjectSlug)
	if allocErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "allocate project app names",
			"Gregale could not check app name availability.", "Retry the scan before deploying.", allocErr)
	}
	for _, w := range allocated {
		if _, chosen := appSlugs[w.Name]; !chosen && w.AppSlug != "" {
			appSlugs[w.Name] = w.AppSlug
		}
	}
	req.AppSlugs = appSlugs
	projectsetup.SetAppSlugs(result.Workloads, appSlugs)
	if scheduleErr := validateScannedSchedules(result.Workloads); scheduleErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
			http.StatusBadRequest, api.CodeSourceInvalid,
			"Invalid project schedule", scheduleErr.Error())
	}
	if selectorProblem := validateWorkloadSelectors("only", req.Only, result.Workloads, true); selectorProblem != nil {
		return nil, state.Project{}, nil, nil, nil, nil, selectorProblem
	}
	if selectorProblem := validateWorkloadSelectors("exclude", req.Exclude, result.Workloads, false); selectorProblem != nil {
		return nil, state.Project{}, nil, nil, nil, nil, selectorProblem
	}
	if len(req.Only) > 0 && len(explicitExcludes) > 0 {
		for _, workload := range result.Workloads {
			if workloadMatchesSelectors(req.Only, workload) && workloadMatchesSelectors(explicitExcludes, workload) {
				return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
					http.StatusConflict, "exclude_only_overlap", "workload is in both --only and --exclude",
					fmt.Sprintf("workload %q at root %q is selected by both filters", workload.Name, workload.RootDir))
			}
		}
	}

	// Server-side secret-scan (closes v1 gap A). Runs on BOTH
	// apply=true and apply=false — the preview contract is "we ran
	// the scan and found redactions needed", so a 422 is honest even
	// when the customer wasn't going to apply. A walk error with no
	// findings fails closed with a 500; findings drive the 422. The
	// walk is bounded by
	// serverSecretScanMaxBytes (1 MiB per file); it intentionally walks
	// excluded/build/VCS directories too because a direct tarball upload
	// must not be able to hide a secret by choosing a directory name.
	// Only credential-format findings refuse the upload; heuristic ones
	// are advisory (ADR-20261026152731). A refusal takes precedence over a
	// walk error; a walk error otherwise fails closed with a 500.
	secretFindings, ssErr := scanExtractedTreeSecrets(req.ScanDir)
	if blocking := secretscan.Blocking(secretFindings); len(blocking) > 0 {
		return nil, state.Project{}, nil, nil, nil, nil, newSecretScanRejectionProblem(blocking)
	}
	if ssErr != nil {
		logCustomerFailure(s.log, "Secret scan failed", ssErr)
		return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
			http.StatusInternalServerError, api.CodeInternal,
			"Secret scan failed", api.DetailServerFailure)
	}

	// Filter --only and --exclude against workload name. Deterministic
	// order preserved (reposcan already sorts). The Intersection
	// check (--only ∩ --exclude = ∅) was already enforced pre-scan
	// after parseScanMultipart returns; the unknown-slug validation
	// runs here, post-scan, against the resolved scan workload set.
	var (
		onlyFilteredW []reposcan.Workload
		filteredW     []reposcan.Workload
		filteredMc    []reposcan.Managed
	)
	for _, wl := range result.Workloads {
		if len(req.Only) > 0 && !workloadMatchesSelectors(req.Only, wl) {
			continue
		}
		onlyFilteredW = append(onlyFilteredW, wl)
		// ADR-124: --exclude drops the workload from filteredW (and
		// therefore from reconcile + builds). The visibility row
		// still surfaces in resp.Skipped via computeAffectedPartition
		// running over result.Workloads.
		if workloadMatchesSelectors(req.Exclude, wl) {
			continue
		}
		if req.PlatformTenantRequired != nil {
			wl.PlatformTenantRequired = req.PlatformTenantRequired
		}
		if wl.PlatformTenantRequired != nil && *wl.PlatformTenantRequired && acct.Plan.ConsumerKeysPerApp() == 0 {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrPlanPlatformTenantRequiredNotAllowed(acct.Plan)
		}
		filteredW = append(filteredW, wl)
	}
	if len(req.Only) > 0 && len(filteredW) == 0 {
		return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(http.StatusConflict,
			"project_selection_empty", "No workloads selected", "all requested workloads are excluded; review the persisted exclusions before deploying")
	}
	// Services left out by --only or --exclude stay valid dependency targets:
	// a partial rollout of compactor,query must not report their store
	// dependency as unknown (ChronoLake finding 10). They are references only,
	// never reconciled, built or counted against quotas.
	dependencyReferences := projectsetup.DependencyReferences(result.Workloads, filteredW)
	// Post-scan exclude-validity check: every entry in req.Exclude
	// must correspond to a real scan workload OR an existing app in
	// the account. A typo would otherwise silently survive and
	// confuse the operator about what was honoured. 400
	// exclude_unknown_slug codes the failure with the unknown slug in
	// the message so the dashboard can render it inline.
	//
	// Existing-app slugs are accepted because operators commonly
	// exclude workloads that exist in the account but were renamed
	// or removed from the current commit (the audit fix at
	// pkg/reconcile/reconcile_test.go::TestReconcile_ExcludePreventsRemove
	// pins the apply-side contract). The Skipped partition below
	// surfaces excluded existing apps in BOTH Unaffected (blast-
	// radius) and Skipped (operator intent) views — see
	// TestScanPartition_ExcludedExistingAppDualView.
	//
	// Code-review fix #2: split persisted-vs-per-deploy
	// slugs in the unknown set. A persisted slug that no
	// longer exists in the repo (the workload was renamed or
	// deleted in a future commit) MUST NOT trip
	// exclude_unknown_slug — otherwise the operator is
	// locked out of subsequent deploys until they run
	// `gregale deployments exclude clear --slug=...` or
	// wait for the 90-day janitor to reap the row. Surface
	// these as StalePersistedExclusions instead; the dashboard
	// can render a "persisted exclusion ignored" badge.
	//
	// Load acctApps early so the exclude-validity check can
	// recognise existing-app slugs alongside scanNames. The same
	// `acctApps` slice is reused by computeAffectedPartition
	// below (Unaffected + Skipped + Removed loops) — one DB
	// round-trip per scan.
	// Resolve managed-Postgres declarations before project/app mutation.
	// This makes scan previews honest and prevents a missing database,
	// environment mismatch, or provisioning database from leaving a
	// partially-applied project behind. The resolved declarations are
	// intentionally reloaded after reconcile for the binding write; the
	// provider-neutral service remains the sole owner of database IDs.
	selectedDatabaseWorkloads := make([]string, 0, len(filteredW))
	for _, workload := range filteredW {
		selectedDatabaseWorkloads = append(selectedDatabaseWorkloads, workload.Name)
	}
	resolvedManifest, manifestProblem := s.loadAndResolveProjectManifest(
		r.Context(), acct, req.ScanDir, selectedDatabaseWorkloads, req.Environment)
	if manifestProblem != nil {
		return nil, state.Project{}, nil, nil, nil, nil, manifestProblem
	}
	// gregale.yaml buckets, resolved before mutation like databases
	// (ADR-20261106105015 §1).
	manifestBuckets, bucketProblem := s.resolveProjectManifestBuckets(r, acct, req.ScanDir, filteredW, req.Environment)
	if bucketProblem != nil {
		return nil, state.Project{}, nil, nil, nil, nil, bucketProblem
	}
	var stalePersistedSlugs []string
	if len(req.Exclude) > 0 {
		scanNames := make(map[string]bool, len(result.Workloads)*2)
		for _, w := range result.Workloads {
			scanNames[strings.ToLower(w.Name)] = true
			if w.AppSlug != "" {
				scanNames[strings.ToLower(w.AppSlug)] = true
			}
			if w.RootDir != "" {
				scanNames[strings.ToLower(w.RootDir)] = true
			}
		}
		existingSlugs := make(map[string]bool, len(acctApps))
		for _, a := range acctApps {
			existingSlugs[strings.ToLower(a.Slug)] = true
		}
		var unknown []string
		if len(persistedSlugs) > 0 {
			persistedSet := make(map[string]bool, len(persistedSlugs))
			for _, slug := range persistedSlugs {
				persistedSet[slug] = true
			}
			for slug := range req.Exclude {
				if scanNames[slug] || existingSlugs[slug] {
					continue
				}
				if persistedSet[slug] {
					stalePersistedSlugs = append(stalePersistedSlugs, slug)
					delete(req.Exclude, slug)
				} else {
					unknown = append(unknown, slug)
				}
			}
		} else {
			for slug := range req.Exclude {
				if scanNames[slug] || existingSlugs[slug] {
					continue
				}
				unknown = append(unknown, slug)
			}
		}
		sort.Strings(stalePersistedSlugs)
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(
				http.StatusBadRequest, "exclude_unknown_slug",
				"exclude slug is not a workload in this commit",
				fmt.Sprintf("unknown: %s", strings.Join(unknown, ", ")))
		}
		// Drop stale persisted slugs from persistedSlugs so
		// the response.PersistedExclusions surface reflects
		// only the actually-applied ones (the audit emit and
		// the apply-side persist-write loop both key off
		// this slice).
		if len(stalePersistedSlugs) > 0 {
			staleSet := make(map[string]bool, len(stalePersistedSlugs))
			for _, slug := range stalePersistedSlugs {
				staleSet[slug] = true
			}
			filtered := persistedSlugs[:0]
			for _, slug := range persistedSlugs {
				if !staleSet[slug] {
					filtered = append(filtered, slug)
				}
			}
			persistedSlugs = filtered
		}
	}
	selection := projectselection.New(req.Only, explicitExcludes, persistedSlugs)
	if apply && environmentProtected {
		if !projectselection.Matches(pt.Selection, selection) {
			return nil, state.Project{}, nil, nil, nil, nil, api.NewProblem(http.StatusConflict,
				"plan_token_stale", "Project selection changed after review", "scan and approve the exact selection before applying to this protected environment")
		}
		if prob := s.consumeProjectPlanApproval(r.Context(), acct, req, planToken); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
	}
	// Managed services (compose image: db, etc.) are not subject to
	// --only — the customer sees them in the plan either way so they
	// know what we're NOT provisioning. That mirrors the §4 fixture
	// (1 managed postgres).
	filteredMc = append(filteredMc, result.Managed...)
	onlyNames := make(map[string]bool, len(onlyFilteredW))
	remainingNames := make(map[string]bool, len(filteredW))
	for _, workload := range onlyFilteredW {
		onlyNames[strings.ToLower(workload.Name)] = true
	}
	for _, workload := range filteredW {
		remainingNames[strings.ToLower(workload.Name)] = true
	}
	excludedNames := make(map[string]bool)
	for _, workload := range result.Workloads {
		name := strings.ToLower(workload.Name)
		if workloadMatchesSelectors(req.Exclude, workload) && !remainingNames[name] {
			excludedNames[name] = true
		}
	}

	// These selectors must be shared by preview and apply: a service omitted
	// by --only or --exclude is a reference, not a reconcile target.
	reconcileExclusions := maps.Clone(req.Exclude)
	if reconcileExclusions == nil {
		reconcileExclusions = make(map[string]bool)
	}
	for name := range excludedNames {
		reconcileExclusions[name] = true
	}
	if len(req.Only) > 0 {
		for _, workload := range result.Workloads {
			name := strings.ToLower(workload.Name)
			if !onlyNames[name] {
				reconcileExclusions[name] = true
			}
		}
	}

	// Crons: any workload with a Schedule string is also a cron. Map
	// to planCron with the workload name; resolve AppID in the apply
	// path from the just-inserted apps.
	crons := projectWorkloadCrons(filteredW)
	warnings := append([]string(nil), result.Warnings...)
	if reconcileProductionEnvironment(req.Environment) {
		if routeWarning := projectAsyncRoutePlanWarning(resolvedManifest.AsyncRoutes, resolvedManifest.AsyncRoutesPresent, req.NoTriggers); routeWarning != "" {
			warnings = append(warnings, routeWarning)
		}
		if routeWarning := projectPathRoutePlanWarning(resolvedManifest.Routes, resolvedManifest.RoutesPresent, req.NoTriggers); routeWarning != "" {
			warnings = append(warnings, routeWarning)
		}
	} else {
		if resolvedManifest.AsyncRoutesPresent || resolvedManifest.RoutesPresent || len(crons) > 0 {
			warnings = append(warnings, "environment deployment leaves production routes and triggers unchanged")
		}
		if releaseWarning := s.environmentReleaseSetWarning(r.Context(), acct.ID, req.ProjectSlug, req.Environment); releaseWarning != "" {
			warnings = append(warnings, releaseWarning)
		}
	}
	if noTriggers {
		if len(crons) > 0 && req.NoTriggers {
			warnings = append(warnings, "triggers skipped by request (--no-triggers); existing trigger state left unchanged")
		}
		crons = nil
	}

	// can_apply computation: apps + crons must fit under the plan
	// caps AND crons must be allowed. We mirror store.ApplyProjectPlan's
	// pre-check (no Tx here — the store is authoritative).
	var observedApps int
	var appCountErr error
	if _, shared := projectaccess.From(r.Context()); shared {
		observedApps = 0
		for _, app := range acctApps {
			// The exempt Gregale Auth app is not a deployed app (ADR-20261206194000).
			if (app.Status == state.AppActive || app.Status == state.AppEvictedCold) && !state.IsDeveloperApp(app) && app.PreviewOfSlug == "" && app.ManagedKind == "" {
				observedApps++
			}
		}
	}
	if _, shared := projectaccess.From(r.Context()); !shared {
		observedApps, appCountErr = s.store.CountDeployedApps(r.Context(), acct.ID)
	}
	if appCountErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "count apps for project scan",
			"Gregale could not check your account's app capacity.",
			"Retry the scan in a moment; if it continues, contact support.", appCountErr)
	}
	// Resolve the project before admission so an existing slug is treated as
	// an update only when it belongs to this exact project member. Matching
	// root/name metadata on an app in another project is still a collision.

	cronInventory, observedCrons, cronInventoryErr := loadCronInventory(r.Context(), s, acctApps)
	if cronInventoryErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "load scheduled jobs for project scan",
			"Gregale could not check your account's scheduled jobs.",
			"Retry the scan in a moment; if it continues, contact support.", cronInventoryErr)
	}
	projectApps := make([]state.App, 0)
	existingProjectCrons := 0
	for _, app := range acctApps {
		if app.ProjectID == projectID && projectID != "" && app.PreviewOfSlug == "" {
			projectApps = append(projectApps, app)
			existingProjectCrons += len(cronInventory[app.ID])
		}
	}
	if resolvedManifest.AsyncRoutesPresent && !noTriggers {
		if problem := validateProjectManifestAsyncRoutes(resolvedManifest.AsyncRoutes, result.Workloads, filteredW, projectApps, req.Exclude); problem != nil {
			return nil, state.Project{}, nil, nil, nil, nil, problem
		}
		if problem := projectAsyncRoutesPlanProblem(acct.Plan, resolvedManifest.AsyncRoutes, filteredW, projectApps); problem != nil {
			return nil, state.Project{}, nil, nil, nil, nil, problem
		}
	}
	if resolvedManifest.RoutesPresent && !noTriggers {
		if problem := validateProjectManifestPathRoutes(resolvedManifest.Routes, result.Workloads, filteredW, projectApps, req.Exclude); problem != nil {
			return nil, state.Project{}, nil, nil, nil, nil, problem
		}
	}
	var asyncRoutePlan []api.PlanAsyncRoute
	if resolvedManifest.AsyncRoutesPresent {
		asyncRoutePlan, manifestProblem = s.planProjectManifestAsyncRoutes(
			r.Context(), acct, result.Workloads, filteredW, projectApps,
			resolvedManifest.AsyncRoutes, noTriggers,
		)
		if manifestProblem != nil {
			return nil, state.Project{}, nil, nil, nil, nil, manifestProblem
		}
	}
	prePartition := computeAffectedPartition(onlyFilteredW, result.Workloads, acctApps, nil, projectID)
	partition := computeAffectedPartition(filteredW, result.Workloads, acctApps, req.Exclude, projectID)
	markAdoptedPartition(&prePartition, adoptions)
	markAdoptedPartition(&partition, adoptions)
	admissionApps := withoutAdoptedApps(acctApps, adoptions)
	if !reconcileProductionEnvironment(req.Environment) {
		prePartition.Removed, partition.Removed = nil, nil
	} else {
		preserved, err := state.EnvironmentOnlyProjectApps(r.Context(), s.store, acct.ID, projectID)
		if err != nil {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not inspect environment-only services")
		}
		preservedSlugs := make(map[string]bool)
		for _, app := range projectApps {
			if preserved[app.ID] {
				preservedSlugs[app.Slug] = true
			}
		}
		kept := func(slug string) bool { return preservedSlugs[slug] }
		if slices.ContainsFunc(partition.Removed, kept) {
			warnings = append(warnings, "production deploy preserves omitted services configured only in another environment; they still count toward app capacity")
		}
		prePartition.Removed = slices.DeleteFunc(prePartition.Removed, kept)
		partition.Removed = slices.DeleteFunc(partition.Removed, kept)
	}
	var preDesiredCrons, desiredCrons []planCron
	if !noTriggers {
		preDesiredCrons = projectCronsWithPreserved(
			projectWorkloadCrons(onlyFilteredW), projectApps, cronInventory,
			func(name string) bool { return len(req.Only) > 0 && !onlyNames[strings.ToLower(name)] },
		)
		desiredCrons = projectCronsWithPreserved(
			crons, projectApps, cronInventory,
			func(name string) bool {
				lname := strings.ToLower(name)
				return (len(req.Only) > 0 && !onlyNames[lname]) || excludedNames[lname]
			},
		)
	}
	preProjectedApps := projectedAppCount(observedApps, prePartition)
	projectedApps := projectedAppCount(observedApps, partition)
	projectedCrons := observedCrons - existingProjectCrons + len(desiredCrons)
	preCronGate := observedCrons - existingProjectCrons + len(preDesiredCrons)
	cronGate := projectedCrons
	if noTriggers {
		// Suppression leaves trigger state untouched. Existing rows must not
		// block a workload-only deploy after a plan downgrade.
		projectedCrons = observedCrons
		preCronGate = 0
		cronGate = 0
	}

	var (
		canApply   bool
		notAllowed bool
		reasons    []string
	)
	// ADR-124 can_apply rescue signal: evaluate the gate twice.
	// preExclude uses result.Workloads (post-`--only`, pre-`--exclude`),
	// the same set the operator would have scanned without
	// excluding anything. canApply uses filteredW (post-`--only`
	// AND post-`--exclude`). The diff surfaces the rescue: a
	// blocked gate flipped to allowed only because --exclude
	// shrunk the workload set below the plan cap. evaluateQuotaGate
	// derives the cron count from workloads internally so both
	// calls are self-contained (no shared scan state).
	preCanApply, preNotAllowed, preReasons, _ := evaluateProjectedQuotaGate(preDesiredCrons, limits, preProjectedApps, preCronGate)
	canApply, notAllowed, reasons, _ = evaluateProjectedQuotaGate(desiredCrons, limits, projectedApps, cronGate)
	slugHolders, holderErr := reconcile.SlugHolders(r.Context(), s.store.AppBySlugIncludingDeleted, result.Workloads, acctApps)
	if holderErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "check project app name availability",
			"Gregale could not check app name availability.", "Retry the scan before deploying.", holderErr)
	}
	preAdmissionReasons := reconcile.WorkloadAdmissionReasonsWithManaged(result.Workloads, result.Managed, admissionApps, projectID)
	preAdmissionReasons = append(preAdmissionReasons, reconcile.ProjectImageLifecycleAdmissionReasons(acct.Plan, result.Workloads)...)
	preAdmissionReasons = append(preAdmissionReasons, reconcile.SlugHolderReasons(acct.ID, projectID, result.Workloads, slugHolders)...)
	appNameBlocklist := s.runtimeConfig.appNameBlocklist()
	preAdmissionReasons = append(preAdmissionReasons, reconcile.BlockedAppNameReasons(withoutAdoptedWorkloads(result.Workloads, adoptions), acctApps, projectID, appNameBlocklist)...)
	var admissionReasons []string
	if len(filteredW) > 0 || len(result.Workloads) == 0 {
		// An actually empty scan is unsafe and must carry the reconcile
		// package's stable empty-plan reason. A non-empty scan that the
		// operator deliberately reduced to zero with --exclude is an
		// applicable no-op; the skipped partition records that intent.
		admissionReasons = reconcile.WorkloadAdmissionReasonsWithManaged(filteredW, filteredMc, admissionApps, projectID, dependencyReferences)
		admissionReasons = append(admissionReasons, reconcile.ProjectImageLifecycleAdmissionReasons(acct.Plan, filteredW)...)
		admissionReasons = append(admissionReasons, reconcile.SlugHolderReasons(acct.ID, projectID, filteredW, slugHolders)...)
		admissionReasons = append(admissionReasons, reconcile.BlockedAppNameReasons(withoutAdoptedWorkloads(filteredW, adoptions), acctApps, projectID, appNameBlocklist)...)
	}
	if !reconcileProductionEnvironment(req.Environment) {
		stageReasons := reconcile.EnvironmentWorkloadAdmissionReasons(filteredW, projectApps)
		admissionReasons = append(admissionReasons, stageReasons...)
		preAdmissionReasons = append(preAdmissionReasons, stageReasons...)
	}
	if len(preAdmissionReasons) > 0 {
		preCanApply = false
		preReasons = append(preReasons, preAdmissionReasons...)
	}
	if len(admissionReasons) > 0 {
		canApply = false
		reasons = append(reasons, admissionReasons...)
	}

	// gateRescuedByExclude fires the slog seam when --exclude
	// flipped a blocked gate to allowed. ADR-124 follow-up #2
	// adds a parallel metric emission alongside the slog; both
	// are observable in production (slog for human triage, the
	// counter for dashboarding + alerting). The reason label
	// comes from gateRescueReason which collapses the templated
	// raw reason to a closed-set vocabulary (12 series total —
	// 4 plans × 3 reasons; pre-instantiated). s.ops may be nil
	// in unit tests; the nil-safe accessor returns a nil
	// counter and we skip the Inc(). This matches the
	// GuestTailFailedTotal caller pattern in cmd/schedd/main.go.
	gateRescuedByExclude := len(req.Exclude) > 0 && !preCanApply && canApply
	responseReasons := planCanApplyReasons(gateRescuedByExclude, preReasons, reasons)
	if gateRescuedByExclude {
		// Code-review fix #4: preReasons (the gate-failure
		// reasons that fired BEFORE --exclude shrank the
		// workload set) are the operationally meaningful
		// signal here — the POST-filter `reasons` are empty by
		// construction when canApply=true (the gate passed).
		// Passing post-filter reasons caused the metric to
		// always emit reason="unknown" on a rescue, defeating
		// the closed-set cardinality budget.
		s.log.Info("plan_gate_rescued_by_exclude",
			slog.String("project_slug", req.ProjectSlug),
			slog.String("account_id", acct.ID),
			slog.Bool("pre_exclude_can_apply", preCanApply),
			slog.Bool("post_exclude_can_apply", canApply),
			slog.Bool("pre_exclude_not_allowed", preNotAllowed),
			slog.Any("reasons", preReasons),
		)
		emitGateRescueMetric(s.ops, string(acct.Plan), preReasons)
	}

	// ADR-124 blast-radius partition: `acctApps` was loaded earlier
	// (above the exclude-validity check) so the same round-trip
	// serves both purposes. ListApps is account-scoped; per-account
	// apps include rows in other projects (intentional — Unaffected
	// is the blast-radius view, project-agnostic).

	// Convert the reposcan carrier slice into the wire-shape DTO so
	// the JSON marshal sees string Tier (matching OpenAPI enum +
	// pkg/api.PlanWorkload.Tier) instead of the raw int the
	// reposcan type carries. See toPlanWorkload / toPlanManaged.
	// The Compose environment's values are read apart from the scan so they
	// never enter a plan; an unreadable one only means nothing is imported.
	composeEnv, composeEnvErr := reposcan.ReadProjectEnv(os.DirFS(req.ScanDir), s.projectScanOptions(acct), result.Workloads)
	if composeEnvErr != nil {
		composeEnv = reposcan.ComposeEnv{}
	}
	// Compose values that call these services over HTTP import as their
	// Gregale addresses (ADR-20261026181020).
	callableServices := make([]string, 0, len(result.Workloads))
	for _, w := range result.Workloads {
		callableServices = append(callableServices, w.Name)
	}
	planScope := req.Environment
	if planScope == "" || req.SafeRelease != nil {
		// An atomic release names production explicitly; its configuration
		// lives in the default scope a production deploy writes. A normal
		// deploy plans in the scope it applies to.
		planScope = api.DefaultEnvScope
	}
	// Compose postgres services become managed databases where the account
	// has managed PostgreSQL (ADR-20261025111824).
	composePostgres, composePostgresReasons, composePostgresErr := s.composePostgresPlan(r.Context(), acct, req.ProjectSlug, planScope,
		filteredMc, filteredW, composeEnv, projectApps)
	if composePostgresErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not plan the project's managed databases")
	}
	// Compose redis services become managed caches (ADR-20261116192126).
	composeRedis, composeRedisReasons, composeRedisErr := s.composeRedisPlan(r.Context(), acct, req.ProjectSlug, planScope,
		filteredMc, filteredW, composeEnv, projectApps)
	if composeRedisErr != nil {
		return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not plan the project's managed caches")
	}
	// A non-production deploy is served at the environment's own hosts, not
	// at the production hostname (Hunt 33 H33-33).
	nonProductionEnvironment := !reconcileProductionEnvironment(req.Environment)
	planEnvironmentID := ""
	if nonProductionEnvironment {
		planEnvironmentID = s.projectEnvironmentID(r.Context(), acct, req.ProjectSlug, req.Environment)
	}
	// Values the project environment shares with every service are set, so
	// the plan does not list them under "Needs a value". A failed read keeps
	// the app-only check: the list is advice, not admission.
	var sharedEnvKeys map[string]bool
	if reader, ok := s.store.(projectsetup.ProjectEnvKeyReader); ok {
		keys, err := projectsetup.ProjectEnvironmentKeys(r.Context(), reader, acct.ID, projectID, planScope)
		if err != nil {
			slog.Default().Warn("project plan: shared environment keys unavailable", "project", req.ProjectSlug, "err", err)
		}
		sharedEnvKeys = keys
	}
	respWorkloads := make([]api.PlanWorkload, len(filteredW))
	for i, w := range filteredW {
		pw := toPlanWorkload(w)
		pw.Action = partition.WillDeploy[i].Action
		pw.ExistingAppID = partition.WillDeploy[i].ID
		var existing *state.App
		for j := range acctApps {
			if pw.ExistingAppID != "" && acctApps[j].ID == pw.ExistingAppID {
				existing = &acctApps[j]
				break
			}
		}
		if existing != nil {
			// The plan shows what the app will have: a production deploy makes
			// internal a service Compose no longer publishes; anything else
			// keeps the app's visibility (ADR-20261107090000).
			pw.Visibility = ""
			if api.NormalizeAppVisibility(existing.Visibility) == api.AppVisibilityInternal ||
				(req.Environment == "" && reposcan.NewWorkloadVisibility(w) == api.AppVisibilityInternal) {
				pw.Visibility = api.AppVisibilityInternal
			}
			if note := projectVisibilityNote(w, *existing, req.Environment == ""); note != "" {
				warnings = append(warnings, note)
			}
			if note := projectAccessNote(w, *existing, acct.Plan, req.Environment == ""); note != "" {
				warnings = append(warnings, note)
			}
		}
		if s.domain != "" && pw.Visibility != api.AppVisibilityInternal && (string(w.Class) == "http" || string(w.Class) == "graphql") {
			slug := w.AppSlug
			if slug == "" {
				slug = w.Name
			}
			pw.PublicURL = "https://" + slug + "." + strings.TrimPrefix(s.domain, ".")
			pw.PublicAuthMode = planWorkloadPublicAuthMode(existing, acct.Plan)
			if w.Access != "" && (existing == nil || req.Environment == "") {
				pw.PublicAuthMode = planWorkloadAccessAuthMode(w, existing, acct.Plan)
			}
			if nonProductionEnvironment {
				// A new app's environment host is known only once it exists.
				pw.PublicURL = ""
				if planEnvironmentID != "" && existing != nil {
					pw.PublicURL = projectEnvironmentWorkloadURL(planEnvironmentID, existing.ID)
				}
			}
		}
		required, err := projectsetup.RequiredNames(os.DirFS(req.ScanDir), w.RootDir)
		if err != nil {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrValidation("invalid required-secret declaration for a selected workload")
		}
		pw.RequiredEnvKeys = required
		unset, err := projectsetup.UnsetEnvKeys(r.Context(), s.store, acct.ID, planScope, existing, w.EnvKeys, required)
		if err != nil {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrCapacity("could not read the configuration of a selected workload")
		}
		unset = projectsetup.WithoutKeys(unset, sharedEnvKeys)
		envImport := projectsetup.PlanEnvImport(composeEnv, w.Name, callableServices, limits, s.privateServiceHTTPS(acct))
		pw.UnsetEnvKeys, pw.ImportedEnvKeys, pw.UnsetEnvKeyReasons = projectsetup.SplitEnvImport(
			withoutRedisProvidedKeys(w.Name, withoutProvidedKeys(w.Name, unset, composePostgres), composeRedis), envImport)
		warnings = append(warnings, projectsetup.RewrittenEnvNotes(w.Name, pw.ImportedEnvKeys, envImport)...)
		warnings = append(warnings, projectsetup.ReservedEnvNotes(w.Name, envImport, composeEnv.Kubernetes[w.Name])...)
		slug := w.AppSlug
		if slug == "" {
			slug = w.Name
		}
		warnings = append(warnings, projectsetup.IngressNotes(w.Name, slug, w.IngressSettings, acct.Plan, limits)...)
		if w.ServiceBindingPolicy == "" && existing != nil {
			pw.ServiceBindingPolicy = existing.Manifest.EffectiveServiceBindingPolicy()
		}
		// The release command the apply runs, including one the service
		// declares in its own directory.
		var releaseNote string
		pw.ReleaseCommand, pw.ReleaseCommandSource, releaseNote = s.planWorkloadReleaseCommand(req.ScanDir, filteredW, w)
		// Two services sharing a directory each report the same refusal.
		if releaseNote != "" && !slices.Contains(warnings, releaseNote) {
			warnings = append(warnings, releaseNote)
		}
		respWorkloads[i] = pw
	}
	if prob := s.markProjectLocalImages(acct, req, filteredW, respWorkloads, apply); prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	if shortfall := s.projectDeployRateShortfall(r.Context(), acct, len(filteredW), timeNow().UTC()); shortfall != "" {
		warnings = append(warnings, "deploy rate: "+strings.TrimPrefix(shortfall, "not deployed: "))
	}
	warnings = append(warnings, s.environmentDependencyNotes(r.Context(), req.Environment, filteredW, projectApps)...)
	warnings = append(warnings, allowCallersNotes(filteredW, result.Workloads, projectApps, acctApps)...)
	respManaged := make([]api.PlanManaged, len(filteredMc))
	for i, m := range filteredMc {
		respManaged[i] = toPlanManaged(m)
		if provision, ok := composePostgres[m.Name]; ok {
			respManaged[i].Provision = planManagedProvision(provision)
			continue
		}
		if provision, ok := composeRedis[m.Name]; ok {
			respManaged[i].Provision = planRedisProvision(provision)
			continue
		}
		respManaged[i].NotProvisionedReason = composePostgresReasons[m.Name]
		if reason, ok := composeRedisReasons[m.Name]; ok {
			respManaged[i].NotProvisionedReason = reason
		}
		respManaged[i].Unbound = unboundDatastoreKeys(composeEnv, filteredW, respWorkloads, m)
		if m.Kind != "postgres" && len(respManaged[i].Unbound) > 0 {
			warnings = append(warnings, fmt.Sprintf(
				"%s (%s) is not run on Gregale and has no managed equivalent; %s will have no value. Set each to an external %s before the first request",
				m.Name, m.Kind, strings.Join(respManaged[i].Unbound, ", "), m.Kind))
		}
	}
	// Databases gregale.yaml creates are reviewed with the Compose ones
	// (ADR-20261106105015 §1).
	respManaged = append(respManaged, manifestDatabasePlan(resolvedManifest.PostgresBindings)...)
	respManaged = append(respManaged, manifestBucketPlan(manifestBuckets)...)
	resp := &scanPlanResponse{
		SafeRelease:           req.SafeRelease,
		ProjectSlug:           req.ProjectSlug,
		RepoFullName:          req.RepoFullName,
		Environment:           req.Environment,
		EnvironmentProtected:  environmentProtected,
		EnvironmentConfigHash: environmentConfigHash,
		ScanSource:            reconcile.DeriveScanSource(filteredW),
		Tier:                  result.Tier.String(),
		Workloads:             respWorkloads,
		Managed:               respManaged,
		Crons:                 crons,
		AsyncRoutes:           asyncRoutePlan,
		Warnings:              warnings,
		// What applies to this source and how to change it, so an agent
		// reading the plan need not search the CLI (ADR-20261112223000 §1).
		FeatureHints: featurehints.For(featurehints.Input{ProjectSlug: req.ProjectSlug, Environment: req.Environment,
			Workloads: respWorkloads, Managed: respManaged}),
		DetectionWarnings: toPlanDetectionWarnings(result.DetectionWarnings),
		ObservedApps:      projectedApps,
		ObservedCrons:     projectedCrons,
		LimitApps:         limits.DeployedApps,
		LimitCrons:        limits.CronLimitPerAccount,
		CanApply:          canApply,
		NotAllowed:        notAllowed,
		// ADR-124 can_apply rescue signal. PreExclude + Rescued
		// are the operator-facing knobs the dashboard renders in
		// the gate card; CanApplyReasons is the human-readable
		// post-exclude failure list, except on a rescued plan where
		// the pre-exclude blockers explain what --exclude repaired.
		CanApplyPreExclude:   preCanApply,
		GateRescuedByExclude: gateRescuedByExclude,
		CanApplyReasons:      responseReasons,
		// ADR-124 follow-up #3 (PR-B commit 5): pass the operator's
		// persist intent through to the apply handler so it can
		// write the deployment_scope_exclusions rows on a
		// successful apply. The scan path accepts the field but
		// does nothing with it (default-OFF posture).
		PersistExclude: req.PersistExclude,
		SourceSHA256:   req.SourceSHA256,
		// Preserve the selector and identity partitions for admission.
		// The ordinary production preview refines WillDeploy and
		// Unaffected after the workload inventory has been populated.
		// Apply replaces Removed with the reconcile result.
		WillDeploy: partition.WillDeploy,
		Unaffected: partition.Unaffected,
		Skipped:    partition.Skipped,
		Removed:    partition.Removed,
		// ADR-124 follow-up #3 — persisted_exclusions mirrors the
		// slugs the apply path folded in from the
		// deployment_scope_exclusions table (when req.Exclude was
		// empty). Empty when no persisted rows exist or when the
		// scan path is preview; the omitempty keeps --json output
		// stable for the common case.
		PersistedExclusions: persistedSlugs,
		// Code-review fix #2: stale_persisted_exclusions is the
		// subset of PersistedExclusions whose slug is no longer
		// in the repo. Surfaced so the dashboard can render a
		// "persisted exclusion ignored" badge instead of failing
		// the deploy with exclude_unknown_slug.
		StalePersistedExclusions: stalePersistedSlugs,
	}
	if reconcileProductionEnvironment(req.Environment) {
		if warning := projectPathRoutePlanWarning(resolvedManifest.Routes, resolvedManifest.RoutesPresent, noTriggers); warning != "" {
			resp.FeatureHints = append(resp.FeatureHints, api.FeatureHint{ID: featurehints.IDProjectPathRoutes, Applied: warning})
		}
	}
	// Keep admission and inventory based on the full selection; refine only
	// the operator-facing build and configuration outcomes.
	ordinaryProduction := reconcileProductionEnvironment(req.Environment) &&
		req.SafeRelease == nil && !req.Migration && len(req.RetryTargets) == 0 && len(req.LocalImages) == 0
	var projectConfig map[string][]string
	if ordinaryProduction && projectID != "" {
		var err error
		bindingNotes := projectBindingNotes(filteredW, resolvedManifest.PostgresBindings, manifestBuckets, composePostgres, composeRedis)
		if resolvedManifest.RoutesPresent && !noTriggers {
			routeNotes, problem := s.projectPathRouteNotes(r.Context(), acct, resolvedManifest.Routes, selectedProjectManifestApps(filteredW, projectApps))
			if problem != nil {
				return nil, state.Project{}, nil, nil, nil, nil, problem
			}
			for slug, notes := range routeNotes {
				bindingNotes[slug] = append(bindingNotes[slug], notes...)
			}
		}
		projectConfig, err = s.projectBuildConfigurations(r.Context(), acct, *req, resp, filteredW, projectApps, bindingNotes)
		if err != nil {
			return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "inspect configuration for project deploy",
				"Gregale could not check which workload settings would change.", "Retry the project deployment plan.", err)
		}
	}
	if !apply && ordinaryProduction && projectID != "" {
		scan := reposcan.Result{Workloads: filteredW, Managed: filteredMc, DependencyReferences: dependencyReferences}
		project := state.Project{ID: projectID, AccountID: acct.ID}
		if err := s.refineProductionBuildPreview(r.Context(), acct, resp, project, scan, projectApps, reconcileExclusions, noTriggers, desiredCrons, projectConfig); err != nil {
			return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "inspect production builds for project preview",
				"Gregale could not check which workloads need a deployment.",
				"Retry the preview in a moment.", err)
		}
	}

	resp.WorkloadNames = map[string]string{}
	for _, app := range acctApps {
		resp.WorkloadNames[app.Slug] = app.WorkloadName
	}
	for _, workload := range result.Workloads {
		resp.WorkloadNames[reconcile.AppSlug(workload)] = workload.Name
	}

	if req.SafeRelease != nil {
		for _, workload := range filteredW {
			if workload.Image == "" {
				continue
			}
			present, err := gregalemanifest.HasSourceManifest(os.DirFS(req.ScanDir), workload.RootDir)
			if err != nil {
				return nil, state.Project{}, nil, nil, nil, nil, api.ErrSourceInvalid("the workload source could not be checked for a Gregale manifest")
			}
			if present {
				return nil, state.Project{}, nil, nil, nil, nil, api.ErrValidation(fmt.Sprintf("workload %q: %s", workload.Name, api.AtomicImageSourceManifestMessage))
			}
		}
		if prob := s.verifySafeReleaseDatastores(r.Context(), acct, req.ProjectSlug, filteredMc, composePostgres, composeRedis); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		if _, _, prob := s.safeProjectSourceApps(r, acct, req, reposcan.Result{Workloads: filteredW, Managed: filteredMc, Tier: result.Tier}, adoptions); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		if err := serviceadditions.ValidatePlanToken(planToken, safeProjectReleaseID(req.SafeRelease)); err != nil {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrValidation(err.Error())
		}
	}
	// ADR-20261205140000: every registry image must be pullable with the
	// credential its pull would use, before the plan or apply goes on.
	if prob := s.checkProjectRegistryImages(r.Context(), acct, req, filteredW, limits); prob != nil {
		return nil, state.Project{}, nil, nil, nil, nil, prob
	}
	// Mint a fresh plan_token unless one was supplied (apply path
	// keeps the caller's; minting a new one would be confusing).
	if planToken == "" {
		reviewedSlugs := map[string]string{}
		for _, workload := range respWorkloads {
			if workload.AppSlug != "" {
				reviewedSlugs[workload.Name] = workload.AppSlug
			}
		}
		names := planNameOptions{AppSlugs: reviewedSlugs, LocalImages: localImageNames(req.LocalImages), Migration: req.Migration, Adopt: req.Adopt, SafeReleaseID: safeProjectReleaseID(req.SafeRelease), Selection: selection,
			OrgID: projectaccess.OrganizationID(r.Context())}
		if req.Migration {
			names.PublicAppsDomain = s.domain
		}
		tok, mintErr := mintPlanToken(acct.ID, req.ProjectSlug, req.RepoFullName, req.ProdBranch, req.InstallID, req.NoTriggers, req.Environment, environmentConfigHash, req.SourceSHA256, req.PlatformTenantRequired, names)
		if mintErr != nil {
			return nil, state.Project{}, nil, nil, nil, nil, customerInternalProblem(s.log, "create project scan token",
				"Gregale could not finish preparing this project scan.",
				"Retry the scan; if it continues, contact support.", mintErr)
		}
		resp.PlanToken = tok
	} else {
		resp.PlanToken = planToken
	}

	// ADR-124: cache the source under its SHA-256 so the dashboard
	// apply handler can replay it without re-uploading (browsers
	// strip file inputs from non-multipart submissions; the operator
	// never re-attaches the tarball). The defer at the top of
	// scanService still removes the original spool file — that
	// cleanup runs AFTER this return, so the cache copy observes a
	// live source. Best-effort: a copy failure is logged (in
	// storePlanCache via the returned error) and the dashboard apply
	// path falls back to "please re-upload". We do NOT fail the
	// scan on cache miss because the CLI flow doesn't need it.
	// Plan-token mint already happened; the cache key is the same
	// SHA-256 the token binds to.
	if cacheErr := storePlanCache(req.SourceSHA256, req.SourcePath, acct.ID); cacheErr != nil {
		s.log.Warn("plan_source cache store failed", slog.String("err", cacheErr.Error()))
	}

	if !apply {
		if len(req.InitialSecrets) > 0 {
			return nil, state.Project{}, nil, nil, nil, nil, api.ErrValidation("initial_secrets is only accepted when applying a project")
		}
		return resp, state.Project{}, nil, nil, nil, nil, nil
	}
	if run := projectmigration.FromContext(r.Context()); run != nil {
		var err error
		req.InitialSecrets, err = run.InitialConfiguration(req.InitialSecrets, filteredW)
		if err != nil {
			return resp, state.Project{}, nil, nil, nil, nil, api.ErrValidation("could not resolve the saved runtime service connections")
		}
	}
	if problem := s.validateProjectInitialSecrets(r, req.InitialSecrets, filteredW, limits); problem != nil {
		return resp, state.Project{}, nil, nil, nil, nil, problem
	}

	// Apply path (PR-G, repo decomposition Phase 5): route every

	// Apply path (PR-G, repo decomposition Phase 5): route every
	// workload-mutating action through pkg/reconcile.Service. The
	// scan-service no longer builds state.App rows directly; the
	// reconcile package owns the diff/apply contract and emits the
	// audit rows. Pre-PR-G this branch built stateApps + stateCrons
	// and handed them to store.ApplyProjectPlan; post-PR-G we hand
	// state.Project + reposcan.Result to reconcileSvc.Reconcile.
	if !canApply {
		// Don't even call Reconcile — quota check is reconcile's
		// job but the handler routes the right HTTP code based on
		// the resp flags. Return a sentinel problem so the handler
		// can branch on canApply=false without parsing.
		var prob *api.Problem
		switch {
		case len(result.Workloads) == 0:
			prob = api.NewProblem(http.StatusUnprocessableEntity, "plan_empty",
				"Project plan is empty", reconcile.EmptyWorkloadPlanReason)
		case len(admissionReasons) > 0:
			prob = api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Project plan is not applicable", strings.Join(admissionReasons, "; "))
		case notAllowed:
			prob = api.ErrPlanCronsNotAllowed(acct.Plan)
		case tooFrequentCronProblem(acct.Plan, limits, desiredCrons) != nil:
			prob = tooFrequentCronProblem(acct.Plan, limits, desiredCrons)
		case projectedApps > limits.DeployedApps:
			prob = api.ErrPlanLimitApps(limits, projectedApps).
				WithPlanUpgrade(acct.Plan, api.PlanFitsApps(projectedApps))
		default:
			prob = api.ErrPlanCronTotal(acct.Plan, api.PlanQuotaScopeAccount, limits.CronLimitPerAccount, projectedCrons)
		}
		return resp, state.Project{}, nil, nil, nil, nil, acct.NamePlanOwner(prob)
	}

	if req.SafeRelease != nil {
		if prob := s.verifySafeReleaseDatastores(r.Context(), acct, req.ProjectSlug, filteredMc, composePostgres, composeRedis); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		scan := reposcan.Result{Workloads: filteredW, Managed: filteredMc, Tier: result.Tier}
		if prob := s.joinSafeProjectRelease(r, acct, req, scan, adoptions); prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		project, apps, prob := s.safeProjectSourceApps(r, acct, req, scan, nil)
		if prob != nil {
			return nil, state.Project{}, nil, nil, nil, nil, prob
		}
		if problem := s.storeDeployRegistryCredentials(r.Context(), acct, project, req.RegistryCredentials); problem != nil {
			return resp, state.Project{}, nil, nil, nil, nil, problem
		}
		if problem := s.stageSafeProjectCommand(r.Context(), acct.ID, project.ID, req); problem != nil {
			return resp, state.Project{}, nil, nil, nil, nil, problem
		}
		if problem := s.stageSafeProjectConfiguration(r.Context(), acct.ID, project.ID, req); problem != nil {
			return resp, state.Project{}, nil, nil, nil, nil, problem
		}
		apps, prob = s.stageSafeProjectAdditions(r.Context(), acct, project.ID, req.SafeRelease, apps)
		if prob != nil {
			return resp, state.Project{}, nil, nil, nil, nil, prob
		}
		// Local images join the atomic release like built services
		// (ADR-20261130140000 amendment 1): staged dark, cut over together.
		builds := s.applyBuildsForAddedChangedOrdered(withProjectLocalImages(r.Context(), req.LocalImages), r, acct, project, req.ScanDir, filteredW, filteredMc, nil, apps, req.Environment, req.OverrideFreeze, noTriggers, nil)
		added, serving := serviceadditions.Partition(apps, req.SafeRelease)
		return resp, project, added, serving, nil, builds, nil
	}
	project := state.Project{
		AccountID:        acct.ID,
		OrgID:            projectaccess.OrganizationID(r.Context()),
		Slug:             req.ProjectSlug,
		RepoFullName:     req.RepoFullName,
		ProductionBranch: req.ProdBranch,
		InstallID:        req.InstallID,
		ScanSource:       resp.ScanSource,
	}
	// CreateProject inserts the projects row and stamps ID +
	// CreatedAt. This MUST happen before reconcile runs — the
	// reconcile path's CreateAppIfUnderQuota cascades a
	// project_id FK (apps.project_id → projects.id), and a NULL
	// project_id would skip the apps_project_workload_uniq
	// enforcement path. Pre-PR-G, store.ApplyProjectPlan inserted
	// project + apps in one Tx; the split here is the cost of
	// the package boundary (pkg/reconcile never imports pkg/state
	// types beyond the Store interface).
	//
	// Atomicity (PR-GH.6 review H9 fix): if the subsequent
	// reconcile fails, the project row is rolled back via
	// store.DeleteProject. apps.project_id is declared ON
	// DELETE SET NULL (migration 00074:74), so any apps
	// reconcile already inserted (per-row Tx) have their FK
	// nulled — they stay durable (audit chain) but no longer
	// appear under any project. The rollback is best-effort:
	// a DeleteProject failure logs but does not mask the
	// reconcile error the caller is returning.
	// Upsert-by-slug (ADR-068 amendment, post-merge review):
	// POST /v1/projects is idempotent on (account_id, slug). A
	// second apply with the same slug re-uses the existing project
	// row so reconcile can diff the workloads (adds / changes /
	// soft-deletes). Without upsert, every diff test (re-apply
	// same body to assert no-op) trips projects_account_slug_uniq
	// and returns 409.
	//
	// Production branch / install_id / scan_source are kept from
	// the original row — the request's values are applied only on
	// the first insert; re-applies leave them alone. Customers
	// change those via the dashboard, not by re-applying. A project
	// created empty takes them from its first deploy
	// (ADR-20261231200000).
	//
	// Race window: two concurrent applies with the same slug both
	// miss ProjectBySlug, both call CreateProject, one wins and the
	// loser hits ErrConflict → we re-load and proceed. Two-step
	// (read-then-insert) is cheaper than ON CONFLICT DO NOTHING +
	// RETURNING + fallback SELECT, and the ErrConflict→reload path
	// is rare.
	var projectCreated bool
	existing, lookupErr := s.store.ProjectBySlug(r.Context(), acct.ID, req.ProjectSlug)
	switch {
	case lookupErr == nil:
		// Reuse existing row. Don't rollback if reconcile fails —
		// the project pre-dated this apply.
		bound, prob := s.bindFirstDeployRepository(r.Context(), existing, project)
		if prob != nil {
			return resp, state.Project{}, nil, nil, nil, nil, prob
		}
		project = bound
		projectCreated = false
	case errors.Is(lookupErr, state.ErrNotFound):
		created, projErr := s.store.CreateProject(r.Context(), project)
		if projErr != nil {
			if errors.Is(projErr, state.ErrConflict) {
				// Lost a race against a concurrent apply — the
				// winner just inserted; re-load and reuse.
				if reloaded, reloadErr := s.store.ProjectBySlug(r.Context(), acct.ID, req.ProjectSlug); reloadErr == nil {
					project = reloaded
					projectCreated = false
				} else if owner, ok := s.projectOwningRepo(r.Context(), project); ok {
					// An account has one project per repository
					// (projects_account_install_repo_uniq); the slug was free.
					return resp, state.Project{}, nil, nil, nil, nil, repositoryHasProject(project.RepoFullName, owner.Slug)
				} else {
					prob := api.NewProblem(http.StatusConflict,
						api.CodeValidation, "Project slug collision",
						"this project slug is already taken")
					return resp, state.Project{}, nil, nil, nil, nil, prob
				}
			} else if errors.Is(projErr, state.ErrNotFound) {
				prob := api.NewProblem(http.StatusNotFound,
					api.CodeValidation, "Account not found", "")
				return resp, state.Project{}, nil, nil, nil, nil, prob
			} else {
				prob := customerInternalProblem(s.log, "create project during apply",
					"Gregale could not create this project.",
					"Retry the deployment in a moment; if it continues, contact support.", projErr)
				return resp, state.Project{}, nil, nil, nil, nil, prob
			}
		} else {
			project = created
			projectCreated = true
		}
	default:
		prob := customerInternalProblem(s.log, "load project during apply",
			"Gregale could not load this project.",
			"Retry the deployment in a moment; if it continues, contact support.", lookupErr)
		return resp, state.Project{}, nil, nil, nil, nil, prob
	}
	// Defer project rollback for any error path below.
	// capturedProb tracks whether we already wrapped the
	// reconcile error; the defer fires BEFORE the return
	// statement so rollback runs first.
	//
	// rollbackCtx is captured explicitly so the defer closure
	// doesn't extend the lifetime of r (contextcheck linter).
	// projectCreated gates the rollback: we only delete a project
	// that THIS request inserted. Re-applying an existing project
	// is upsert-by-slug (ADR-068 amendment); a reconcile failure
	// there must not DeleteProject the customer's pre-existing
	// row, which would orphan any apps the customer has since
	// provisioned through the dashboard.
	rollbackCtx := r.Context()
	var capturedProb *api.Problem
	defer func() {
		if capturedProb != nil && projectCreated && project.ID != "" {
			if dErr := s.store.DeleteProject(rollbackCtx, project.ID); dErr != nil {
				// Best-effort: a DeleteProject failure doesn't
				// mask the underlying reconcile error the
				// caller is returning. The DeleteProject's own
				// ErrNotFound is fine (concurrent delete raced).
				if !errors.Is(dErr, state.ErrNotFound) {
					s.log.Warn("apid: rollback project on reconcile error",
						"project_id", project.ID, "err", dErr)
				}
			}
		}
	}()
	// ADR-20261205140000: the deploy's registry credentials go on the
	// project before any service is created or changed, so the first
	// pulls already use them.
	if problem := s.storeDeployRegistryCredentials(r.Context(), acct, project, req.RegistryCredentials); problem != nil {
		capturedProb = problem
		return resp, state.Project{}, nil, nil, nil, nil, problem
	}

	// ADR-20261219113705 slice 3: adopted apps join the project before
	// reconcile, which then treats them as its members.
	adopted, problem := s.adoptProjectApps(r, acct, project, adoptions)
	if problem != nil {
		capturedProb = problem
		return resp, state.Project{}, nil, nil, nil, nil, problem
	}

	// Build the cron name list (handler uses index parity to look up
	// the AppID post-reconcile). Order is the same as the scan order
	// (reposcan sorts by Name), and reconcile's workloadToDraftApp
	// preserves that order in Result.Added — so the handler's
	// resp.CronNames[i] ↔ Result.Added/Changed slug lookup is safe.
	for i := range crons {
		resp.CronNames = append(resp.CronNames, crons[i].WorkloadName)
	}

	// Hand off to reconcile.Service. The post-Reconcile Result
	// carries Added (creates), Changed (updates), Removed (soft-
	// deletes), and Alerts (guard-tripped notifications). The
	// handler reads Added + Changed to build the slug→ID map for
	// cron stamping and to emit per-app NotifyAppChanged.
	//
	// The reposcan.Result handed to reconcile is the --only-filtered
	// subset, mirroring the legacy stateApps construction at the top
	// of this branch (filteredW). The tier + warnings + managed
	// metadata pass through verbatim — only Workloads is filtered.
	filteredScan := reposcan.Result{
		Workloads:            filteredW,
		DependencyReferences: dependencyReferences,
		Managed:              filteredMc,
		Tier:                 result.Tier,
		Warnings:             warnings,
		DetectionWarnings:    result.DetectionWarnings,
	}

	// preRemoveIdToSlug maps each app's ID to its pre-remove slug.
	// Built BEFORE reconcile runs because reconcile's applyRemove
	// calls SoftDeleteAppCascade (which sets status='deleted'),
	// and AppsForProject filters `status<>'deleted'`
	// (pgstore.go:3593, memstore.go:2061) — a post-reconcile read
	// would miss every just-removed app. Code-review finding #2:
	// the earlier version called AppsForProject AFTER reconcile,
	// so resp.Removed was always empty even when reconcile
	// correctly soft-deleted the apps. The dashboard ApplyResult
	// banner + CLI `faas apply` JSON both lied to operators about
	// what was deleted.
	preRemoveApps, preLoadErr := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
	if preLoadErr != nil {
		prob := customerInternalProblem(s.log, "load workloads before project apply",
			"Gregale could not load this project's existing workloads.",
			"Retry the deployment in a moment; if it continues, contact support.", preLoadErr)
		capturedProb = prob
		return resp, state.Project{}, nil, nil, nil, nil, prob
	}
	preRemoveIdToSlug := make(map[string]string, len(preRemoveApps))
	for _, a := range preRemoveApps {
		preRemoveIdToSlug[a.ID] = a.Slug
	}

	reconcileInputs := toReconcileInputs(*req, project, filteredScan)
	excludeList := make([]string, 0, len(reconcileExclusions))
	for selector := range reconcileExclusions {
		excludeList = append(excludeList, selector)
	}
	sort.Strings(excludeList)
	var rec reconcile.Result
	var recErr error
	if reconcileProductionEnvironment(req.Environment) {
		rec, recErr = s.reconcileSvc.ReconcileWithCrons(r.Context(), project, filteredScan,
			reconcileInputs.CommitSHA, reconcileInputs.Branch, excludeList, nil)
	} else {
		rec, recErr = s.reconcileSvc.ReconcileEnvironment(r.Context(), project, filteredScan, req.Environment, reconcileInputs.CommitSHA, environmentProtected)
	}
	if recErr != nil {
		// Map reconcile-package errors into the existing RFC 7807
		// problem shapes so the handler can use a single dispatch
		// path. mapReconcileError returns nil for nil err, so the
		// caller can guard on prob != nil.
		mapped := mapReconcileError(recErr)
		if mapped != nil {
			var prob *api.Problem
			if mapped.Quota != nil {
				prob = acct.NamePlanOwner(quotaProblem(acct.Plan, limits, mapped.Quota))
			} else {
				prob = trafficproblem.Policy(recErr, api.NewProblem(mapped.Status, mapped.Code, mapped.Msg, ""))
			}
			capturedProb = prob
			return resp, state.Project{}, nil, nil, nil, nil, prob
		}
		// mapReconcileError returned nil for nil err — unreachable
		// here, but defensively pass through as 500.
		prob := customerInternalProblem(s.log, "apply project workloads",
			"Gregale could not apply this project's workloads.",
			"Review the project status before retrying; contact support if it remains incomplete.", recErr)
		capturedProb = prob
		return resp, state.Project{}, nil, nil, nil, nil, prob
	}
	s.reconcileWorkloadCredentials(r.Context(), rec.Changed)
	// Reconcile has committed the rows in rec.Added. Every step below can
	// still fail, so those failures return the project and rec.Added with
	// the problem: the caller must still send kind=created, the only live
	// event on which schedd claims a node. Without it apps.node_id stays
	// NULL and every gateway wake fails (2026-11-25, project 8624ac80).
	postReconcileProblem := func(prob *api.Problem) (*scanPlanResponse, state.Project, []state.App, []state.App, []string, []appliedBuild, *api.Problem) {
		return resp, project, rec.Added, nil, nil, nil, prob
	}

	// Compute removed slugs. rec.Removed is a list of IDs; the
	// handler needs slugs to soft-delete the corresponding crons
	// (workloads dropped from the scan no longer appear in
	// resp.Crons so the slug→ID lookup in handlers_decompose.go
	// returns empty — without removedSlugs the handler would 500
	// on a removed workload that previously had a cron). The
	// `preRemoveIdToSlug` map is built BEFORE reconcile (see
	// above); here we just resolve each removed ID through it.
	removedSlugs := make([]string, 0, len(rec.Removed))
	for _, id := range rec.Removed {
		if slug, ok := preRemoveIdToSlug[id]; ok {
			removedSlugs = append(removedSlugs, slug)
		}
	}
	needsProjectApps := len(req.RetryTargets) > 0 || !noTriggers || len(req.Secrets) > 0 || len(resolvedManifest.PostgresBindings) > 0
	var currentProjectApps []state.App
	if needsProjectApps {
		// Reconcile has already committed the project/app rows. A binding
		// provider error is therefore returned without deleting a newly
		// created project: the next deploy can retry the idempotent binding
		// operation against the durable app instead of orphaning active apps
		// when project_id is nulled by rollback.
		apps, appsErr := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if appsErr != nil {
			prob := customerInternalProblem(s.log, "load workloads for project manifest reconciliation",
				"Gregale could not load this project's workloads to apply its manifest.",
				"Retry the deployment in a moment; if it continues, contact support.", appsErr)
			return postReconcileProblem(prob)
		}
		currentProjectApps = apps
		if !reconcileProductionEnvironment(req.Environment) {
			for i := range currentProjectApps {
				currentProjectApps[i], appsErr = state.ResolveAppForEnvironment(r.Context(), s.store, currentProjectApps[i], req.Environment)
				if appsErr != nil {
					return postReconcileProblem(api.ErrCapacity("could not load environment workload settings"))
				}
			}
		}
	}
	if len(resolvedManifest.PostgresBindings) > 0 {
		if _, prob := s.bindResolvedManagedPostgresBindings(r.Context(), acct, resolvedManifest.PostgresBindings, currentProjectApps); prob != nil {
			return postReconcileProblem(prob)
		}
	}
	if resolvedManifest.AsyncRoutesPresent && !noTriggers {
		selectedApps := selectedProjectManifestApps(filteredW, currentProjectApps)
		if prob := s.applyProjectManifestAsyncRoutes(r.Context(), acct, resolvedManifest.AsyncRoutes, true, false, selectedApps); prob != nil {
			return postReconcileProblem(prob)
		}
	}
	if resolvedManifest.RoutesPresent && !noTriggers {
		selectedApps := selectedProjectManifestApps(filteredW, currentProjectApps)
		if prob := s.applyProjectManifestPathRoutes(r.Context(), acct, resolvedManifest.Routes, true, false, selectedApps); prob != nil {
			return postReconcileProblem(prob)
		}
	}

	// Fold the reconcile Result into the legacy return shape. The
	// handler reads the third slot (added) and fourth slot
	// (changed) to:
	//
	//  - emit per-app NotifyAppChanged with kind=created for
	//    rec.Added entries and kind=updated for rec.Changed entries
	//  - soft-delete crons whose workload_name is in removedSlugs
	//
	// Each slice carries post-insert/post-update rows with valid
	// IDs (reconcile's CreateAppIfUnderQuota stamps ID + CreatedAt;
	// UpdateApp stamps UpdatedAt).
	//
	// Apply-time build enqueue (PR-A, repo decomposition Phase 5
	// close-the-loop): for every added + changed app, stage a
	// per-workload tarball from req.ScanDir and call
	// apidsource.Enqueue. Partial failure is by design — see
	// applyBuildsForAddedChanged for the rationale. The handler
	// renders the results in the apply response so the CLI's
	// `faas apply` flow can show "app X: deployment Y, build Z".
	//
	// ScanDir lifetime: this function reads from req.ScanDir,
	// which is cleaned up by the handler's defer on req.ScanDir
	// (registered above). Defers fire in reverse order, so the
	// handler's defer runs AFTER this function returns — meaning
	// req.ScanDir is still on disk while staging reads it, which
	// is what we want. A future refactor that moves the ScanDir
	// cleanup into this func must keep staging reads ahead of
	// the cleanup.
	buildChanged := rec.Changed
	if len(req.RetryTargets) > 0 {
		seen := make(map[string]bool)
		for _, app := range buildChanged {
			seen[app.ID] = true
		}
		for _, app := range currentProjectApps {
			if _, retry := req.RetryTargets[app.ID]; retry && !seen[app.ID] {
				buildChanged = append(buildChanged, app)
			}
		}
	}
	if reconcileProductionEnvironment(req.Environment) && len(req.RetryTargets) == 0 {
		apps, appsErr := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if appsErr != nil {
			prob := customerInternalProblem(s.log, "load workloads for production deployment",
				"Gregale could not load this project's workloads to deploy.",
				"Retry the deployment in a moment; if it continues, contact support.", appsErr)
			return postReconcileProblem(prob)
		}
		down, downErr := productionAppsWithoutRelease(r.Context(), s.store, selectedProjectManifestApps(filteredW, apps), rec.Added, buildChanged)
		if downErr != nil {
			prob := customerInternalProblem(s.log, "inspect production deployments",
				"Gregale could not check which workloads still need a release.",
				"Retry the deployment in a moment; if it continues, contact support.", downErr)
			return postReconcileProblem(prob)
		}
		buildChanged = append(append([]state.App(nil), buildChanged...), down...)
	}
	if !reconcileProductionEnvironment(req.Environment) {
		apps, appsErr := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if appsErr != nil {
			prob := customerInternalProblem(s.log, "load workloads for environment deployment",
				"Gregale could not load this project's workloads to deploy the environment.",
				"Retry the deployment in a moment; if it continues, contact support.", appsErr)
			return postReconcileProblem(prob)
		}
		firstBuilds, firstErr := environmentAppsWithoutLiveDeployment(r.Context(), s.store, selectedProjectManifestApps(filteredW, apps), req.Environment, rec.Added, buildChanged)
		if firstErr != nil {
			prob := customerInternalProblem(s.log, "inspect environment deployments",
				"Gregale could not check which workloads this environment still needs to deploy.",
				"Retry the deployment in a moment; if it continues, contact support.", firstErr)
			return postReconcileProblem(prob)
		}
		buildChanged = append(append([]state.App(nil), buildChanged...), firstBuilds...)
	}
	// An adopted app already serves its own production deployment, so
	// productionAppsWithoutRelease skips it; the deploy still builds it.
	buildChanged, adoptedErr := s.appendUnbuiltAdoptedApps(r.Context(), buildChanged, rec.Added, adopted)
	if adoptedErr != nil {
		return postReconcileProblem(customerInternalProblem(s.log, "load adopted apps",
			"Gregale could not load the apps this deploy moved into the project.",
			"Retry the deployment in a moment; if it continues, contact support.", adoptedErr))
	}
	if len(req.Secrets) > 0 {
		selectedApps := selectedProjectManifestApps(filteredW, currentProjectApps)
		// Declarations come from every scanned service, not the --only
		// selection: a key only an unselected service names is that
		// service's, and must not land on the selected ones (boa
		// multi-service deploy, 2026-11-21).
		if prob := s.applyProjectDeploySecrets(r, acct, selectedApps, result.Workloads, req.Environment, req.Secrets); prob != nil {
			return postReconcileProblem(prob)
		}
		// Secret-only redeploys also need a build, even if source reconciliation
		// left app metadata unchanged. Avoid duplicating newly added/changed apps.
		touched := make(map[string]bool, len(rec.Added)+len(buildChanged))
		for _, app := range rec.Added {
			touched[app.ID] = true
		}
		for _, app := range buildChanged {
			touched[app.ID] = true
		}
		for _, app := range selectedApps {
			if !touched[app.ID] {
				buildChanged = append(buildChanged, app)
				touched[app.ID] = true
			}
		}
	}
	if len(req.LocalImages) > 0 {
		// A service supplied from local Docker deploys its new image even
		// when the Compose source left its app unchanged (ADR-20261130140000).
		buildChanged = withProjectLocalImageApps(selectedProjectManifestApps(filteredW, currentProjectApps), rec.Added, buildChanged, req.LocalImages)
	}
	if len(req.InitialSecrets) > 0 {
		apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if err != nil {
			return postReconcileProblem(api.ErrCapacity("could not load project configuration targets"))
		}
		scope := req.Environment
		if scope == "" {
			scope = api.DefaultEnvScope
		}
		problem := projectsetup.Apply(r.Context(), s.store, acct.ID, scope, apps, req.InitialSecrets, limits,
			func(ctx context.Context, app state.App, scope, key, value string) *api.Problem {
				return s.persistProjectInitialSecret(r.WithContext(ctx), acct, app, scope, key, value, limits)
			})
		if problem != nil {
			return postReconcileProblem(problem)
		}
	}
	// Opted-in Compose values fill what is still unset, after the secrets
	// above, so a key configured either way keeps that value.
	importScope := req.Environment
	if importScope == "" {
		importScope = api.DefaultEnvScope
	}
	if problem := s.importComposeEnv(r, acct, project.ID, importScope, composeEnv, filteredW, limits); problem != nil {
		return postReconcileProblem(problem)
	}
	if req.Environment == "" {
		if problem := s.applyComposeInternalVisibility(r, acct, project.ID, filteredW); problem != nil {
			return postReconcileProblem(problem)
		}
		if problem := s.applyProjectServiceAccess(r, acct, preRemoveApps, filteredW); problem != nil {
			return postReconcileProblem(problem)
		}
	}
	if len(composePostgres) > 0 {
		apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if err != nil {
			return postReconcileProblem(api.ErrCapacity("could not load project database targets"))
		}
		if problem := s.applyComposePostgres(r.Context(), acct, importScope, composePostgres, apps); problem != nil {
			return postReconcileProblem(problem)
		}
	}
	if len(composeRedis) > 0 {
		apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if err != nil {
			return postReconcileProblem(api.ErrCapacity("could not load project cache targets"))
		}
		if problem := s.applyComposeRedis(r, acct, importScope, composeRedis, apps); problem != nil {
			return postReconcileProblem(problem)
		}
	}
	s.recordProjectComposeDatastores(r.Context(), acct, project, req.Environment, result.Managed)
	if len(manifestBuckets) > 0 {
		apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if err != nil {
			return postReconcileProblem(api.ErrCapacity("could not load project bucket targets"))
		}
		if problem := s.applyProjectManifestBuckets(r.Context(), acct, manifestBuckets, apps); problem != nil {
			return postReconcileProblem(problem)
		}
	}
	buildAdded := rec.Added
	if run := projectmigration.FromContext(r.Context()); run != nil {
		apps, err := s.store.AppsForProject(r.Context(), acct.ID, project.ID)
		if err != nil {
			return postReconcileProblem(api.ErrCapacity("could not journal migration services"))
		}
		buildChanged, err = run.Prepare(r.Context(), project.ID, apps)
		if err != nil {
			var problem *api.Problem
			if errors.As(err, &problem) {
				return postReconcileProblem(problem)
			}
			return postReconcileProblem(api.ErrCapacity("could not journal deployment identities; reload migration progress"))
		}
		buildAdded = nil
	}
	var cronPlans map[string]projectDeploymentCronPlan
	if !noTriggers {
		buildChanged, cronPlans = s.planProjectDeploymentCrons(r.Context(), acct, selectedProjectManifestApps(filteredW, currentProjectApps), buildAdded, buildChanged, desiredCrons)
	}
	builds := s.applyBuildsForAddedChangedOrdered(withProjectLocalImages(r.Context(), req.LocalImages), r, acct, project, req.ScanDir, filteredW, filteredMc, buildAdded, buildChanged, req.Environment, req.OverrideFreeze, noTriggers, cronPlans, dependencyReferences)
	// ADR-124: surface the destructive subset on the response so the
	// apply handler can render Removed in the same blast-radius
	// envelope the preview offered. SoftDeleteAppCascade runs
	// inside applyActions (pkg/reconcile/apply.go:242-251), already
	// audited and idempotent — this is just the wire projection.
	resp.Removed = removedSlugs
	if ordinaryProduction {
		recordProductionAcceptedBuilds(resp, builds, rec.Added, projectConfig)
		if tracker := deploystaging.ProjectSubmissionFromContext(r.Context()); tracker != nil {
			tracker.RecordConfigurationOnly(resp.FeatureHints, currentProjectApps)
		}
	}
	return resp, project, rec.Added, rec.Changed, removedSlugs, builds, nil
}

func planCanApplyReasons(gateRescuedByExclude bool, preExclude, postExclude []string) []string {
	if gateRescuedByExclude {
		return preExclude
	}
	return postExclude
}

// parseScanMultipart reads the multipart body, spools, validates, and
// extracts the tarball. On success, req.SourcePath points at the
// original tarball (cleaned up by the caller), req.ScanDir at the
// extracted root (cleaned up by the caller), and req.SourceSHA256 at
// the hex digest of the compressed bytes.
func parseScanMultipart(r *http.Request, acct state.Account, limits api.Limits) (*scanPlanRequest, *api.Problem) {
	// Multipart cap before parsing — mirrors createDeployment.
	// Leave bounded room for multipart headers and the small metadata fields;
	// validateAndSpool independently enforces the exact source-file limit.
	max := int64(limits.SourceTarballMaxMB)*1024*1024 + 1*1024*1024 + api.ProjectSecretsMaxJSONBytes(limits)
	r.Body = http.MaxBytesReader(nil, r.Body, max)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad multipart", err.Error())
	}
	var (
		appSlugs               map[string]string
		appSlugPrefix          string
		appSlugsSet            bool
		migration              bool
		adopt                  bool
		adoptSet               bool
		sourcePath             string
		onlySet                = map[string]bool{}
		excludeSet             = map[string]bool{}
		projectSlug            string
		repoFullName           string
		prodBranch             = "main"
		installID              int64
		persistExclude         bool
		noTriggers             bool
		platformTenantRequired *bool
		environment            string
		approvalToken          string
		overrideFreeze         string
		projectSlugSet         bool
		secrets                map[string]string
		secretsSet             bool
		releaseConfig          json.RawMessage
		releaseConfigSet       bool
		initialSecrets         api.ProjectInitialSecrets
		initialSecretsSet      bool
		localImages            map[string]string
		imagePins              map[string]api.ProjectImagePin
		registryCredentials    []api.PutAppRegistryCredentialRequest
	)
	parsed := false
	defer func() {
		if !parsed && sourcePath != "" {
			_ = os.Remove(sourcePath)
		}
	}()
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad multipart", perr.Error())
		}
		name := part.FormName()
		switch name {
		case "app_slugs":
			if appSlugsSet {
				return nil, api.ErrValidation("app_slugs must be supplied once")
			}
			appSlugsSet = true
			body, readErr := io.ReadAll(io.LimitReader(part, api.ProjectAppSlugsMaxBytes+1))
			if readErr != nil || len(body) > api.ProjectAppSlugsMaxBytes || json.Unmarshal(body, &appSlugs) != nil {
				return nil, api.ErrValidation("app_slugs must be a bounded object of repository service names and Gregale app names")
			}
		case "adopt":
			body, readErr := io.ReadAll(io.LimitReader(part, 8))
			value, parseErr := strconv.ParseBool(string(body))
			if readErr != nil || parseErr != nil {
				return nil, api.ErrValidation("adopt must be true or false")
			}
			adopt, adoptSet = value, true
		case "migration":
			body, readErr := io.ReadAll(io.LimitReader(part, 8))
			value, parseErr := strconv.ParseBool(string(body))
			if readErr != nil || parseErr != nil {
				return nil, api.ErrValidation("migration must be true or false")
			}
			migration = value
		case "initial_secrets":
			if initialSecretsSet {
				return nil, api.ErrValidation("initial_secrets must be supplied once")
			}
			initialSecretsSet = true
			body, readErr := io.ReadAll(io.LimitReader(part, defaultJSONBodyMaxBytes+1))
			if readErr != nil || int64(len(body)) > defaultJSONBodyMaxBytes || json.Unmarshal(body, &initialSecrets) != nil {
				return nil, api.ErrValidation("initial_secrets must be a bounded object of workload names and secret values")
			}
		case "source":
			if sourcePath != "" {
				return nil, api.ErrValidation("source must be supplied once")
			}
			if vErr := assertMultipartFileName(part); vErr != nil {
				return nil, vErr
			}
			path, n, vErr := validateAndSpool(part, limits)
			if vErr != nil {
				return nil, vErr
			}
			sourcePath = path
			_ = n
		case api.ProjectLocalImagesField:
			if localImages != nil {
				return nil, api.ErrValidation("local_images must be supplied once")
			}
			var prob *api.Problem
			if localImages, prob = parseProjectLocalImages(part); prob != nil {
				return nil, prob
			}
		case api.ProjectImagePinsField:
			if imagePins != nil {
				return nil, api.ErrValidation("image_pins must be supplied once")
			}
			var prob *api.Problem
			if imagePins, prob = serviceadditions.ParseImagePins(part); prob != nil {
				return nil, prob
			}
		case api.ProjectRegistryCredentialsField:
			if registryCredentials != nil {
				return nil, api.ErrValidation("registry_credentials must be supplied once")
			}
			var prob *api.Problem
			if registryCredentials, prob = registrycreds.ParseDeployField(part); prob != nil {
				return nil, prob
			}
		case "app_slug_prefix":
			b, readErr := io.ReadAll(io.LimitReader(part, 64))
			appSlugPrefix = strings.TrimSpace(string(b))
			if readErr != nil || reposcan.ValidateSlugPrefix(appSlugPrefix) != nil {
				return nil, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"Invalid app name prefix", "app_slug_prefix must be at most 30 lowercase letters, digits and hyphens, starting with a letter")
			}
		case "project_slug":
			projectSlugSet = true
			b, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid project slug", "could not read project_slug")
			}
			projectSlug = strings.TrimSpace(string(b))
			if !api.ValidProjectSlug(projectSlug) {
				return nil, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"Invalid project slug", "project_slug must contain 1-63 lowercase letters, digits, or internal hyphens")
			}
		case "repo_full_name":
			b, _ := io.ReadAll(io.LimitReader(part, 256))
			repoFullName = strings.TrimSpace(string(b))
		case "production_branch":
			b, _ := io.ReadAll(io.LimitReader(part, 64))
			prodBranch = strings.TrimSpace(string(b))
			if prodBranch == "" {
				prodBranch = "main"
			}
		case "install_id":
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			//nolint:errcheck // empty input → installID stays 0; the
			// apply handler treats 0 as "no install binding" (issue #313).
			_, _ = fmt.Sscanf(string(b), "%d", &installID)
		case "only":
			b, _ := io.ReadAll(io.LimitReader(part, 1024))
			for _, s := range strings.Split(string(b), ",") {
				s = strings.ToLower(strings.TrimSpace(s))
				if s != "" {
					onlySet[s] = true
				}
			}
		case "exclude":
			// ADR-124 inverse-allowlist. Same lowercased/trimmed
			// shape as `only` so the wire contract is symmetric.
			b, _ := io.ReadAll(io.LimitReader(part, 1024))
			for _, s := range strings.Split(string(b), ",") {
				s = strings.ToLower(strings.TrimSpace(s))
				if s != "" {
					excludeSet[s] = true
				}
			}
		case "persist_exclude":
			// ADR-124 follow-up #3 (PR-B commit 5): write-side
			// flag. The scan path accepts and ignores; the apply
			// path triggers CreateDeploymentScopeExclusion per
			// excluded slug on a successful apply. Empty value or
			// absent field = false (the default-OFF posture).
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			v := strings.ToLower(strings.TrimSpace(string(b)))
			// strconv.ParseBool accepts "1", "t", "T", "TRUE",
			// "true", "True", "0", "f", "F", "FALSE", "false",
			// "False" — broader than the hand-rolled
			// {"true","1","yes"} set, and matches the convention
			// of the other 6 boolean fields in the package
			// (code-review finding #8).
			if v != "" {
				if parsed, perr := strconv.ParseBool(v); perr == nil {
					persistExclude = parsed
				}
			}
		case "no_triggers":
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			parsed, parseErr := strconv.ParseBool(strings.TrimSpace(string(b)))
			if parseErr != nil {
				return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid no_triggers", "no_triggers must be true or false")
			}
			noTriggers = parsed
		case "platform_tenant_required":
			b, _ := io.ReadAll(io.LimitReader(part, 32))
			parsed, parseErr := strconv.ParseBool(strings.TrimSpace(string(b)))
			if parseErr != nil {
				return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"Invalid platform_tenant_required", "platform_tenant_required must be true or false")
			}
			platformTenantRequired = &parsed
		case "environment":
			b, readErr := io.ReadAll(io.LimitReader(part, api.MaxEnvScopeLen+1))
			if readErr != nil || len(b) > api.MaxEnvScopeLen {
				return nil, api.ErrSourceInvalid("environment is too long")
			}
			environment = strings.TrimSpace(string(b))
		case "release_config":
			if releaseConfigSet {
				return nil, api.ErrValidation("release_config must appear only once")
			}
			releaseConfigSet = true
			raw, err := io.ReadAll(io.LimitReader(part, api.ProjectReleaseConfigMaxBytes+1))
			if err != nil {
				return nil, api.ErrValidation("release configuration could not be read")
			}
			releaseConfig, _, err = api.NormalizeProjectReleaseConfig(raw)
			if err != nil {
				return nil, api.ErrValidation(err.Error())
			}
		case "secrets":
			if secretsSet {
				return nil, api.ErrValidation("secrets must appear only once")
			}
			secretsSet = true
			var secretProblem *api.Problem
			secrets, secretProblem = readProjectDeploySecrets(part, limits)
			if secretProblem != nil {
				return nil, secretProblem
			}
		case "override_freeze":
			b, readErr := io.ReadAll(io.LimitReader(part, 4*api.ReleaseFreezeReasonMax+1))
			if readErr != nil || len(b) > 4*api.ReleaseFreezeReasonMax {
				return nil, api.ErrValidation("override_freeze must be a reason of at most 200 characters")
			}
			overrideFreeze = strings.TrimSpace(string(b))
		case "approval_token":
			b, readErr := io.ReadAll(io.LimitReader(part, 512))
			if readErr != nil {
				return nil, api.ErrSourceInvalid("could not read approval_token")
			}
			approvalToken = strings.TrimSpace(string(b))
		default:
			_, _ = io.Copy(io.Discard, part)
		}
		_ = part.Close()
	}
	if sourcePath == "" {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Source required", "multipart applies require a 'source' file field")
	}
	if !projectSlugSet {
		// default to repo dir basename — but we don't have it here.
		// Fall back to a random placeholder; the handler can correct
		// if it has extra context (--repo on the CLI).
		projectSlug = "project-" + randomToken(6)
	}
	if repoFullName != "" && !validProjectRepoFullName(repoFullName) {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid repository", "repo_full_name must be owner/name")
	}
	if installID < 0 {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid installation", "install_id must be zero or a positive integer")
	}
	if (repoFullName == "") != (installID == 0) {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Incomplete repository binding", "repo_full_name and install_id must be provided together")
	}

	if migration && (!noTriggers || repoFullName != "" || installID != 0) {
		return nil, api.ErrValidation("migration requires automatic deployments and triggers to be disabled")
	}

	// Hash the spooled bytes BEFORE extract (extract consumes the
	// file handle). SHA-256 over the compressed bytes is the
	// plan_token's hash field.
	hash, hashErr := hashFileSHA256(sourcePath)
	if hashErr != nil {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid,
			"Bad source", hashErr.Error())
	}

	// Extract to disk and validate the §11 hardening posture.
	lim := defaultExtractLimits(limits)
	scanDir, prob := extractTarGzToDir(sourcePath, lim)
	if prob != nil {
		return nil, prob
	}

	parsed = true
	return &scanPlanRequest{
		AppSlugs:               appSlugs,
		AppSlugPrefix:          appSlugPrefix,
		LocalImages:            localImages,
		ImagePins:              imagePins,
		RegistryCredentials:    registryCredentials,
		Migration:              migration,
		Adopt:                  adopt,
		AdoptSet:               adoptSet,
		SourcePath:             sourcePath,
		SourceSHA256:           hash,
		ScanDir:                scanDir,
		ProjectSlug:            projectSlug,
		RepoFullName:           repoFullName,
		ProdBranch:             prodBranch,
		InstallID:              installID,
		Only:                   onlySet,
		Exclude:                excludeSet,
		PersistExclude:         persistExclude,
		NoTriggers:             noTriggers,
		InitialSecrets:         initialSecrets,
		PlatformTenantRequired: platformTenantRequired,
		Environment:            environment,
		ApprovalToken:          approvalToken,
		Secrets:                secrets,
		ReleaseConfig:          releaseConfig,
		OverrideFreeze:         overrideFreeze,
	}, nil
}

// hashFileSHA256 streams the file through SHA-256 without loading
// the whole thing into memory. The cap is enforced by the
// MaxBytesReader above so this can't pin apid.
func hashFileSHA256(path string) (string, error) {
	//nolint:forbidigo // path is the daemon-spooled tarball from
	// FAAS_SCAN_SPOOL_ROOT (set by scanService); not customer input.
	// The lint tripwire for customer-path os.Open is in cmd/gregale.
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type planNameOptions struct {
	LocalImages      []string
	Selection        *projectselection.Filters
	PublicAppsDomain string
	AppSlugs         map[string]string
	Migration        bool
	Adopt            bool
	// SafeReleaseID binds an atomic project release's baseline and policy.
	SafeReleaseID string
	// OrgID is the organization of a company-project scan.
	OrgID string
}

// mintPlanToken produces the base64-JSON blob. The hash is the
// SHA-256 of the source bytes (the apply handler re-hashes and
// compares). AccountID prevents token-reuse across accounts.
func mintPlanToken(accountID, slug, repoFullName, productionBranch string, installID int64, noTriggers bool, environment, configHash, hashHex string, platformTenantRequired *bool, names ...planNameOptions) (string, error) {
	pt := planTokenWire{
		Selection:              projectselection.New(nil, nil, nil),
		Hash:                   hashHex,
		AccountID:              accountID,
		Slug:                   slug,
		RepoFullName:           repoFullName,
		ProductionBranch:       productionBranch,
		InstallID:              installID,
		NoTriggers:             noTriggers,
		PlatformTenantRequired: platformTenantRequired,
		Environment:            environment,
		ConfigHash:             configHash,
		TSUnix:                 nowUnix(),
	}
	if len(names) > 0 {
		pt.AppSlugs = names[0].AppSlugs
		pt.LocalImages = names[0].LocalImages
		pt.Migration = names[0].Migration
		pt.Adopt = names[0].Adopt
		pt.PublicAppsDomain = names[0].PublicAppsDomain
		pt.SafeReleaseID = names[0].SafeReleaseID
		pt.OrgID = names[0].OrgID
		if names[0].Selection != nil {
			pt.Selection = names[0].Selection
		}
	}
	b, err := json.Marshal(pt)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

func samePlatformTenantPolicy(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// loadCronInventory returns every cron on the already-loaded account apps.
// Preview uses the inventory to replace only the current project's desired
// rows while retaining --only/--exclude siblings. The store repeats quota
// checks transactionally and remains authoritative for races.
func loadCronInventory(ctx context.Context, s *server, apps []state.App) (map[string][]state.Cron, int, error) {
	inventory := make(map[string][]state.Cron, len(apps))
	var total int
	for _, a := range apps {
		cs, err := s.store.ListCronsForApp(ctx, a.ID)
		if err != nil {
			return nil, 0, err
		}
		inventory[a.ID] = cs
		total += len(cs)
	}
	return inventory, total, nil
}

func projectCronsWithPreserved(
	desired []planCron,
	projectApps []state.App,
	inventory map[string][]state.Cron,
	preserve func(workloadName string) bool,
) []planCron {
	out := append([]planCron(nil), desired...)
	for _, app := range projectApps {
		if !preserve(app.WorkloadName) {
			continue
		}
		for _, cron := range inventory[app.ID] {
			if len(cron.Command) > 0 {
				continue
			}
			out = append(out, planCron{
				WorkloadName: app.WorkloadName,
				Schedule:     cron.Schedule,
				Path:         cron.Path,
				Enabled:      cron.Enabled,
			})
		}
	}
	return out
}

// --- response side helpers --------------------------------------------------

// nowUnix returns the current time in seconds. The plan_token's TS
// field is informational — the hash is the load-bearing field —
// but exposing a function variable lets tests freeze the clock.
var nowUnix = func() int64 { return time.Now().Unix() }

// projectScanOptions are the capability-gated scan options for an account.
// They are decided by account rules alone, as githubd decides them, so a
// push deploy rescans with the options the account reviewed
// (ADR-20261029093621 §7). Without a gate (unit tests) every option is on.
func (s *server) projectScanOptions(acct state.Account) reposcan.ScanOptions {
	subject := platformflags.Subject{AccountID: acct.ID}
	return reposcan.ScanOptions{
		KubernetesManifests:       s.capGate == nil || s.capGate.Enabled(reposcan.KubernetesManifestsCapability, subject),
		HTTPSTransportUnavailable: !s.privateServiceHTTPS(acct),
		ResourceLabels:            s.capGate == nil || s.capGate.Enabled(resourcelabels.Capability, subject),
		Functions:                 s.capGate == nil || s.capGate.Enabled(reposcan.RepositoryFunctionsCapability, subject),
	}
}

// privateServiceHTTPS decides the private-service-https capability for an
// account, by account rules as githubd does (ADR-20261029230000). Without a
// gate (unit tests) it is on.
func (s *server) privateServiceHTTPS(acct state.Account) bool {
	return s.capGate == nil || s.capGate.Enabled(api.PrivateServiceHTTPSCapability, platformflags.Subject{AccountID: acct.ID})
}

// projectApplyEnqueueError is the customer-facing reason a workload of a
// project apply was not queued. Hunt 32 H32-34: a control-plane stall showed
// only "enqueue failed (server logs carry the detail)", with no cause, no
// hint that a retry would work and no request id to quote. A Problem from
// admission is customer-safe and is shown as is; anything else stays generic
// (it can carry row ids and spool paths) but names the request.
func projectApplyEnqueueError(r *http.Request, err error) string {
	requestID := middleware.RequestIDFrom(r)
	if problem := api.AsProblem(err); problem != nil && problem.Title != "" {
		reason := problem.Title
		if problem.Detail != "" {
			reason += ": " + problem.Detail
		}
		return fmt.Sprintf("not queued: %s (request %s)", reason, requestID)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Sprintf("not queued: the control plane was busy; nothing was deployed for this workload, so retry the deploy (request %s)", requestID)
	}
	return fmt.Sprintf("enqueue failed; nothing was deployed for this workload. Retry, and quote request %s if it fails again", requestID)
}

// planWorkloadPublicAuthMode is the public URL auth an app will have after
// apply: its own mode, or the plan default for a new app. Open is omitted.
// The plan listed a Pro app as "Public on the internet" while its URL answered
// 401 for want of an API key (Hunt 32 H32-30).
func planWorkloadPublicAuthMode(existing *state.App, plan api.Plan) string {
	mode := plan.PublicAuthModeDefault()
	if existing != nil {
		mode = existing.PublicAuthMode
	}
	if mode == "" || mode == api.AppPublicAuthModeOpen {
		return ""
	}
	return mode
}

// projectOwningRepo is the account's existing project for the repository a
// new project would bind, when there is one. A create that conflicts with it
// is not a slug collision.
func (s *server) projectOwningRepo(ctx context.Context, project state.Project) (state.Project, bool) {
	if project.RepoFullName == "" || project.InstallID == 0 {
		return state.Project{}, false
	}
	owner, err := s.store.ProjectByRepo(ctx, project.AccountID, project.InstallID, project.RepoFullName)
	if err != nil || owner.Slug == project.Slug {
		return state.Project{}, false
	}
	return owner, true
}
