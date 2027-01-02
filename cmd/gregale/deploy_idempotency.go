package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const maxDeployIdempotencyKeyLength = 255

// deployIdempotencyIntent is the local deploy input that determines whether
// two invocations represent the same deployment. The source digest is the
// content identity for local/tarball deploys; image and source-ref fields
// cover the two paths where the CLI does not have source bytes.
type deployIdempotencyIntent struct {
	OverrideEnv              map[string]string             `json:"override_env,omitempty"`
	Replaces                 string                        `json:"replaces,omitempty"`
	Slug                     string                        `json:"slug"`
	Shape                    shape                         `json:"shape"`
	Runtime                  string                        `json:"runtime,omitempty"`
	Handler                  string                        `json:"handler,omitempty"`
	Image                    string                        `json:"image,omitempty"`
	Repo                     string                        `json:"repo,omitempty"`
	HasSecrets               bool                          `json:"has_secrets,omitempty"`
	LocalImages              bool                          `json:"local_images,omitempty"`
	Ref                      string                        `json:"ref,omitempty"`
	SourceBranch             string                        `json:"source_branch,omitempty"`
	SourceSHA256             string                        `json:"source_sha256,omitempty"`
	IssueSourceMapsSHA256    string                        `json:"issue_source_maps_sha256,omitempty"`
	SourceRoot               string                        `json:"source_root,omitempty"`
	Profile                  string                        `json:"profile,omitempty"`
	Dockerfile               bool                          `json:"dockerfile,omitempty"`
	PlatformTenantRequired   *bool                         `json:"platform_tenant_required,omitempty"`
	PublicAuth               *api.PublicAuthBlock          `json:"public_auth,omitempty"`
	RequireAuthn             *bool                         `json:"require_authn,omitempty"`
	AppProtocol              string                        `json:"app_protocol,omitempty"`
	ExecutionMode            string                        `json:"execution_mode,omitempty"`
	RestartPolicy            string                        `json:"restart_policy,omitempty"`
	StartupDeadlineS         int                           `json:"startup_deadline_s,omitempty"`
	MaxRetries               int                           `json:"max_retries,omitempty"`
	Reason                   string                        `json:"reason,omitempty"`
	Tag                      string                        `json:"tag,omitempty"`
	DeployedBy               string                        `json:"deployed_by,omitempty"`
	PRNumber                 int                           `json:"pr_number,omitempty"`
	TrafficPercent           int                           `json:"traffic_percent,omitempty"`
	CanaryPreset             string                        `json:"canary_preset,omitempty"`
	CanaryStages             string                        `json:"canary_stages,omitempty"`
	CanaryAudience           string                        `json:"canary_audience,omitempty"`
	CanaryAudienceFor        string                        `json:"canary_audience_for,omitempty"`
	Environment              string                        `json:"environment,omitempty"`
	RollbackOn5xx            *bool                         `json:"rollback_on_5xx,omitempty"`
	DisableStartupCPUBoost   *bool                         `json:"disable_startup_cpu_boost,omitempty"`
	OverrideFreeze           string                        `json:"override_freeze,omitempty"`
	ReleaseAt                string                        `json:"release_at,omitempty"`
	ReleaseNotify            []string                      `json:"release_notify,omitempty"`
	Healthcheck              *api.DeploymentHealthcheck    `json:"healthcheck,omitempty"`
	ReadinessProbe           *api.DeploymentReadinessProbe `json:"readiness_probe,omitempty"`
	NoTriggers               bool                          `json:"no_triggers,omitempty"`
	ProjectSlug              string                        `json:"project_slug,omitempty"`
	DeployOnly               string                        `json:"deploy_only,omitempty"`
	DeployExclude            string                        `json:"deploy_exclude,omitempty"`
	MCPTaskMigrationOverride bool                          `json:"mcp_task_migration_override,omitempty"`
	AcceptMigrationRisks     bool                          `json:"accept_migration_risks,omitempty"`
	AcceptAPIChanges         bool                          `json:"accept_api_changes,omitempty"`
}

// validateDeployIdempotencyKey validates the user-facing logical key before
// it is hashed into transport-scoped wire keys. Rejecting controls prevents
// malformed HTTP headers while still allowing the normal printable key set.
func validateDeployIdempotencyKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	if len(key) > maxDeployIdempotencyKeyLength {
		return fmt.Errorf("must be at most %d characters (got %d)", maxDeployIdempotencyKeyLength, len(key))
	}
	for _, r := range key {
		if r < 0x21 || r == 0x7f {
			return errors.New("must contain printable characters only")
		}
	}
	return nil
}

// deployIdempotencyKey returns the invocation's logical retry key. An explicit key is
// intentionally treated as a logical key and scoped below per transport so a
// source-ref deploy cannot collide with a multipart deploy in apid's
// account-wide replay cache.
func deployIdempotencyKey(explicit string, intent deployIdempotencyIntent) (string, error) {
	explicit = strings.TrimSpace(explicit)
	if err := validateDeployIdempotencyKey(explicit); err != nil {
		return "", err
	}
	if explicit != "" {
		return explicit, nil
	}
	// Mutable refs must get a fresh identity per invocation; otherwise a live
	// replay can hide a newer branch or tag head for the cache's entire TTL.
	// Secret bundles also need a fresh identity without exposing value digests.
	// The key remains fixed for every transport retry within this invocation.
	// An image tag is mutable too: `app:latest` re-pushed and deployed again
	// replayed the earlier, still-live deployment, so the new image never
	// shipped (deploy-path review P9). Only a digest-pinned image is stable.
	// --local-images uploads images the source tarball does not describe, so
	// a rebuilt image with unchanged source is a new deploy as well.
	if (intent.Repo != "" && !immutableDeployRef(intent.Ref)) || intent.HasSecrets || intent.LocalImages ||
		(intent.Image != "" && !immutableImageRef(intent.Image)) {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return "", fmt.Errorf("create deploy retry identity: %w", err)
		}
		return "gregale-deploy-" + hex.EncodeToString(nonce[:]), nil
	}
	payload, err := json.Marshal(intent)
	if err != nil {
		return "", fmt.Errorf("encode deploy intent: %w", err)
	}
	digest := sha256.Sum256(payload)
	return "gregale-deploy-" + hex.EncodeToString(digest[:]), nil
}

// deployOperationIdempotencyKey scopes a logical deploy key to one wire
// operation. The server's replay cache is keyed by account + key, not by
// route, so each resumable chunk and terminal operation must have its own
// deterministic key while retries of that operation reuse it.
func deployOperationIdempotencyKey(base, operation string) string {
	base = strings.TrimSpace(base)
	operation = strings.TrimSpace(operation)
	if base == "" || operation == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(base + "\x00" + operation))
	return "gregale-" + operation + "-" + hex.EncodeToString(digest[:])
}

// immutableImageRef reports whether image names its content by digest
// (name@sha256:<64 hex>); a tag can point at a new image at any time.
func immutableImageRef(image string) bool {
	_, digest, ok := strings.Cut(strings.TrimSpace(image), "@sha256:")
	if !ok || len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// Only a full commit SHA is immutable; short SHAs, branches, and tags can move.
func immutableDeployRef(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	_, err := hex.DecodeString(ref)
	return err == nil
}
