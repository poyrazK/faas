package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"strings"

	"github.com/onebox-faas/faas/pkg/sourcecontext"
)

// newMultipartWriterWithSourceRoot builds the multipart/form-data writer used
// by DeployMultipartWithSourceRoot. The slug field is shipped for apid's
// optional path-validator (the URL path is the source of truth — see
// cmd/apid/handlers.go createDeployment), but the server actually keys off
// the {slug} URL component. The dockerfile flag gates function-runner vs
// Dockerfile builds (apid/dispatch).
//
// Annotation, source-provenance, and rollout fields are emitted when
// supplied. Pointer booleans preserve an explicit false; nil skips the field
// and lets the server apply its documented default.
func newMultipartWriterWithSourceRoot(dst *bytes.Buffer, slug string, dockerfile bool, runtime, handler, sourceRoot string, a DeployAnnotations) *multipart.Writer {
	w := multipart.NewWriter(dst)
	// slug is redundant (URL has it too) but apid accepts it for log
	// clarity. Don't error if the writer fails — the caller checks
	// via err on Close/CreateFormFile.
	_ = w.WriteField("slug", slug)
	if dockerfile {
		_ = w.WriteField("dockerfile", "true")
	}
	if runtime != "" {
		_ = w.WriteField("runtime", runtime)
	}
	if handler != "" {
		_ = w.WriteField("handler", handler)
	}
	if sourceRoot != "" {
		_ = w.WriteField("source_root", sourceRoot)
	}
	if a.Scope != "" {
		_ = w.WriteField("scope", a.Scope)
	}
	if a.SourceURL != "" {
		_ = w.WriteField("source_url", a.SourceURL)
	}
	if a.CommitSHA != "" {
		_ = w.WriteField("commit_sha", a.CommitSHA)
	}
	if a.Environment != "" {
		_ = w.WriteField("environment", a.Environment)
	}
	if a.Reason != "" {
		_ = w.WriteField("reason", a.Reason)
	}
	if a.Tag != "" {
		_ = w.WriteField("tag", a.Tag)
	}
	if a.DeployedBy != "" {
		_ = w.WriteField("deployed_by", a.DeployedBy)
	}
	if a.PRNumber > 0 {
		_ = w.WriteField("pr_number", fmt.Sprintf("%d", a.PRNumber))
	}
	if a.TrafficPercent != nil {
		_ = w.WriteField("traffic_percent", fmt.Sprintf("%d", *a.TrafficPercent))
	}
	if a.Canary != nil {
		if raw, err := json.Marshal(a.Canary); err == nil {
			_ = w.WriteField("canary", string(raw))
		}
	}
	if a.RollbackOn5xx != nil {
		_ = w.WriteField("rollback_on_5xx", fmt.Sprintf("%t", *a.RollbackOn5xx))
	}
	if a.DisableStartupCPUBoost != nil {
		_ = w.WriteField("disable_startup_cpu_boost", fmt.Sprintf("%t", *a.DisableStartupCPUBoost))
	}
	if a.MCPTaskMigrationOverride {
		_ = w.WriteField("mcp_task_migration_override", "true")
	}
	if a.AcceptMigrationRisks {
		_ = w.WriteField("accept_migration_risks", "true")
	}
	if a.AcceptAPIChanges {
		_ = w.WriteField("accept_api_changes", "true")
	}
	if a.OverrideFreeze != "" {
		_ = w.WriteField("override_freeze", a.OverrideFreeze)
	}
	if a.ReleaseAt != "" {
		_ = w.WriteField("release_at", a.ReleaseAt)
	}
	for _, channel := range a.ReleaseNotify {
		_ = w.WriteField("release_notify", channel)
	}
	if a.Healthcheck != nil {
		if raw, err := json.Marshal(a.Healthcheck); err == nil {
			_ = w.WriteField("healthcheck", string(raw))
		}
	}
	if a.LivenessProbe != nil {
		if raw, err := json.Marshal(a.LivenessProbe); err == nil {
			_ = w.WriteField("liveness_probe", string(raw))
		}
	}
	if a.ReadinessProbe != nil {
		if raw, err := json.Marshal(a.ReadinessProbe); err == nil {
			_ = w.WriteField("readiness_probe", string(raw))
		}
	}
	if len(a.OverrideEnv) > 0 {
		if raw, err := json.Marshal(a.OverrideEnv); err == nil {
			_ = w.WriteField("override_env", string(raw))
		}
	}
	if a.NoTriggers {
		_ = w.WriteField("no_triggers", "true")
	}
	if len(a.Workflows) > 0 {
		if raw, err := json.Marshal(a.Workflows); err == nil {
			_ = w.WriteField("workflows", string(raw))
		}
	}
	companions := a.Companions
	fieldName := "companions"
	if len(companions) == 0 {
		companions = a.Sidecars
		fieldName = "sidecars"
	}
	if len(companions) > 0 {
		if raw, err := json.Marshal(companions); err == nil {
			_ = w.WriteField(fieldName, string(raw))
		}
	}
	return w
}

// newDevSourceMultipartWriter extends the canonical deploy multipart shape
// with content-addressed developer-source metadata. A missing baseRevision
// means source is a complete snapshot; otherwise source contains changed
// entries and deleted is applied against the advertised cached base.
func newDevSourceMultipartWriter(dst *bytes.Buffer, slug string, dockerfile bool, runtime, handler, sourceRoot string, a DeployAnnotations, baseRevision, targetRevision string, deleted []string) *multipart.Writer {
	w := newMultipartWriterWithSourceRoot(dst, slug, dockerfile, runtime, handler, sourceRoot, a)
	if baseRevision != "" {
		_ = w.WriteField("dev_source_base", baseRevision)
	}
	_ = w.WriteField("dev_source_target", targetRevision)
	if len(deleted) > 0 {
		if raw, err := json.Marshal(deleted); err == nil {
			_ = w.WriteField("dev_source_deleted", string(raw))
		}
	}
	if a.DevBuildNow {
		_ = w.WriteField("dev_source_build_now", "true")
	}
	return w
}

// DeployAnnotations is the annotation surface shared by every
// CLI-driven deploy path (issue #977 / ADR-116). Zero values mean
// "no annotation"; the server treats them as NULL on the row. Optional
// rollout policies use pointers so explicit false values can be preserved.
type DeployAnnotations struct {
	// Scope selects the named environment scope the deployment should read at
	// wake time. Empty means the server's default scope. The CLI populates it
	// from declarative managed-database dependencies so compute and database
	// bindings always resolve the same sealed environment.
	Scope string
	// SourceURL and CommitSHA identify the exact upstream revision that
	// produced a local source deployment. They are provenance-only: the
	// server never fetches from SourceURL and the archive bytes remain the
	// trust root. Empty values mean the source was not associated with a
	// repository (for example an image or hand-built tarball deploy).
	SourceURL   string
	CommitSHA   string
	Environment string // registered project environment; resolved by apid
	// SourceBranch is source-ref-only provenance for CI pushes that request
	// an immutable SHA while wanting the server to guard the originating branch.
	SourceBranch string
	Reason       string // free text, ≤280 chars (DB CHECK)
	Tag          string // closed-set enum (DB CHECK; handler validates too)
	DeployedBy   string // human-readable actor label
	PRNumber     int    // positive int (DB CHECK; 0 collapses to NULL)
	Workflows    []WorkflowSpec
	Companions   Companions
	// Sidecars is the deprecated transport name retained for older callers.
	Sidecars Sidecars
	// Rollout options share this transport envelope so local directory,
	// tarball, developer-source, and source-ref deploys preserve the same
	// semantics as image JSON deploys. The pointer preserves explicit zero.
	TrafficPercent           *int
	Canary                   *CanaryPresetSpec
	MCPTaskMigrationOverride bool
	// AcceptMigrationRisks deploys although the app blocks risky migrations.
	AcceptMigrationRisks bool
	// AcceptAPIChanges deploys although the app blocks breaking API changes.
	AcceptAPIChanges       bool
	RollbackOn5xx          *bool
	DisableStartupCPUBoost *bool
	Healthcheck            *DeploymentHealthcheck
	// LivenessProbe replaces the plan-default /healthz liveness probe. apid
	// ignores it on a plan without liveness probes (Free).
	LivenessProbe *DeploymentLivenessProbe
	// ReadinessProbe takes a failing instance out of routing until it
	// passes again, without restarting it (multipart field readiness_probe).
	ReadinessProbe *DeploymentReadinessProbe
	// OverrideFreeze is CreateDeploymentRequest.OverrideFreeze.
	OverrideFreeze string
	// ReleaseAt and ReleaseNotify are CreateDeploymentRequest's.
	ReleaseAt     string
	ReleaseNotify []string
	// OverrideEnv applies non-secret environment values to this deployment
	// revision only on multipart source/developer-source transports. The
	// source-ref JSON request has a separate, explicit shape. Use the sealed
	// app-secret surface for credentials.
	OverrideEnv map[string]string
	NoTriggers  bool // skip manifest trigger reconciliation
	// DevBuildNow asks a developer-source sync to build at once instead of
	// holding its build back behind a live patch (ADR-20261021221906). Ignored by
	// every other transport.
	DevBuildNow bool
}

func normalizeMultipartSourceRoot(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	// Preserve an explicit archive-root selection instead of omitting it and
	// accidentally using the app's configured nested root.
	return sourcecontext.Normalize(raw)
}
