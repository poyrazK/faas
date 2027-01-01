package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// API keys (spec §4.2, §11). The plaintext key is shown to the user exactly once
// (at creation); only its SHA-256 is stored. Keys are prefixed so they are
// greppable in incident response and detectable in leaked-secret scanners.
const (
	// APIKeyPrefix marks live keys. A test/sandbox prefix can be added later.
	APIKeyPrefix = "fp_live_"
	// APIKeyOIDCKeyPrefix marks short-lived OIDC-derived bearer tokens
	// (issue #270 / ADR-101). Same entropy as APIKeyPrefix (24 bytes)
	// but prefix-disjoint so the two validators don't cross-match.
	// The middleware dispatches on prefix in pkg/auth/middleware.
	APIKeyOIDCKeyPrefix = "fp_oidc_"
	// AgentRunTokenPrefix marks a keyless CI run token: an hour's bearer a
	// GitHub Actions run exchanged its OIDC token for, which acts as one
	// agent key (ADR-20261211105719). Prefix-disjoint from
	// APIKeyOIDCKeyPrefix, so an apid that predates run tokens never
	// mistakes one for a deploy bearer.
	AgentRunTokenPrefix = "fp_run_"
	// DeployTokenPrefix marks long-lived credentials scoped to one app.
	// Keeping a distinct, registered prefix lets secret scanners identify
	// leaked CI credentials without confusing them with account keys.
	DeployTokenPrefix = "fp_deploy_"
	// PlatformTenantAccessTokenPrefix marks a tenant-bound self-service bearer
	// bound to one platform tenant. It is accepted only on tenant-self routes.
	PlatformTenantAccessTokenPrefix = "fp_tenant_"
	// apiKeyRandomBytes is the entropy behind each key.
	apiKeyRandomBytes                    = 24
	platformTenantAccessTokenRandomBytes = 32
)

const (
	// ObjectS3AccessKeyPrefix makes Gregale-issued S3 credentials easy to
	// identify in logs and secret scanners without exposing secret material.
	ObjectS3AccessKeyPrefix = "GRGA"
	objectS3AccessKeyBytes  = 10 // 80-bit public lookup identifier.
	objectS3SecretBytes     = 30 // 240-bit secret, encoded to 40 characters.
)

// GenerateObjectS3Credential returns an AWS SDK-compatible access-key pair.
// The secret is shown once and must be sealed before persistence; unlike an
// API bearer token it must remain recoverable because SigV4 verification
// recomputes a request HMAC.
func GenerateObjectS3Credential() (accessKeyID, secretAccessKey string, err error) {
	access := make([]byte, objectS3AccessKeyBytes)
	if _, err := rand.Read(access); err != nil {
		return "", "", fmt.Errorf("api: generate S3 access key: %w", err)
	}
	secret := make([]byte, objectS3SecretBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", "", fmt.Errorf("api: generate S3 secret: %w", err)
	}
	accessKeyID = ObjectS3AccessKeyPrefix + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(access)
	secretAccessKey = base64.RawStdEncoding.EncodeToString(secret)
	return accessKeyID, secretAccessKey, nil
}

// Consumer keys (ADR-120 / issue #975 item #5). End-customer-of-an-app
// credentials; distinct from api_keys because they are scoped to a
// single (account_id, app_id) pair (D1) and exposed to the public
// internet (every customer of the app sees one — hence 2× the
// entropy). Prefix-disjoint from APIKeyPrefix / APIKeyOIDCKeyPrefix
// so the three validators never cross-match.
//
// Wire format: `ck_<8-hex-prefix>_<64-hex-secret>`. The prefix is the
// human-shareable portion (16 bits of randomness per key, ~65k
// possible prefixes; sufficient to namespace keys inside one app).
// The trailing 64 hex chars are 32 bytes of crypto/rand — see
// ADR-120 §D2.
const (
	// ConsumerKeyPrefix marks consumer keys. Greppable in incident
	// response without leaking the secret.
	ConsumerKeyPrefix = "ck_"
	// consumerKeyPrefixBytes is the entropy behind the prefix
	// segment of the plaintext (32 bits = 4 bytes = 8 hex chars).
	// 32 bits chosen because the (app_id, prefix) UNIQUE index in
	// migration 00329 guarantees no two keys share a prefix inside
	// one app — see ADR-120 §D2 for the collision-probability math.
	consumerKeyPrefixBytes = 4
	// consumerKeySecretBytes is the entropy behind the secret
	// segment of the plaintext (256 bits = 32 bytes = 64 hex chars).
	// 1.33× apiKeyRandomBytes (24 bytes) because consumer keys are
	// public-internet-exposed while api_keys only circulate inside
	// the account operator's CI fleet.
	consumerKeySecretBytes = 32
)

// GenerateAPIKey mints a new key, returning the plaintext (to show the user once)
// and its SHA-256 hash (to store). The plaintext is never persisted.
func GenerateAPIKey() (plaintext string, hash []byte, err error) {
	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, fmt.Errorf("api: generate key: %w", err)
	}
	plaintext = APIKeyPrefix + hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, sum[:], nil
}

// GenerateOIDCKey mints a short-lived OIDC-derived bearer (ADR-101).
// Same entropy policy as GenerateAPIKey (apiKeyRandomBytes) but
// prefixed APIKeyOIDCKeyPrefix so the wire format is greppable
// separately from long-lived api_keys. Returned plaintext is shown
// to the caller once; the hash is what the store persists on
// oidc_exchanged_tokens.token_hash.
func GenerateOIDCKey() (plaintext string, hash []byte, err error) {
	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, fmt.Errorf("api: generate OIDC key: %w", err)
	}
	plaintext = APIKeyOIDCKeyPrefix + hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, sum[:], nil
}

// GenerateAgentRunToken mints a keyless CI run token (ADR-20261211105719)
// with GenerateOIDCKey's entropy. The store keeps only its hash.
func GenerateAgentRunToken() (plaintext string, hash []byte, err error) {
	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, fmt.Errorf("api: generate agent run token: %w", err)
	}
	plaintext = AgentRunTokenPrefix + hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, sum[:], nil
}

// GenerateDeployToken mints a per-app deploy bearer. The plaintext is
// returned exactly once; callers persist only its SHA-256 hash.
func GenerateDeployToken() (plaintext string, hash []byte, err error) {
	buf := make([]byte, apiKeyRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, fmt.Errorf("api: generate deploy token: %w", err)
	}
	plaintext = DeployTokenPrefix + hex.EncodeToString(buf)
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, sum[:], nil
}

// GeneratePlatformTenantAccessToken mints a high-entropy tenant-bound bearer.
// Plaintext is returned once; only its SHA-256 is persisted.
func GeneratePlatformTenantAccessToken() (plaintext, prefix string, hash []byte, err error) {
	buf := make([]byte, platformTenantAccessTokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", nil, fmt.Errorf("api: generate platform tenant access token: %w", err)
	}
	secret := hex.EncodeToString(buf)
	plaintext = PlatformTenantAccessTokenPrefix + secret
	prefix = PlatformTenantAccessTokenPrefix + secret[:8]
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, prefix, sum[:], nil
}

// HashAPIKey returns the SHA-256 of a plaintext key for lookup/comparison.
func HashAPIKey(plaintext string) []byte {
	sum := sha256.Sum256([]byte(plaintext))
	return sum[:]
}

// GenerateConsumerKey mints a new consumer key (ADR-120 / issue #975
// item #5). Wire format `ck_<8-hex-prefix>_<64-hex-secret>`. The
// plaintext is shown to the operator exactly once (PR #5-B's
// handlers_consumer_keys POST response); the SHA-256 hash is what
// the store persists on consumer_keys.hashed_secret.
//
// Returns the plaintext, the hex-encoded prefix segment (for the
// store's `prefix` column — used by the (app_id, prefix) hot-path
// index), and the SHA-256 of the FULL plaintext (NOT of the secret
// alone, so a secret reused across two prefixes produces two
// different hashes — see ADR-120 §Security notes).
func GenerateConsumerKey() (plaintext string, prefix string, hash []byte, err error) {
	prefixBuf := make([]byte, consumerKeyPrefixBytes)
	if _, err := rand.Read(prefixBuf); err != nil {
		return "", "", nil, fmt.Errorf("api: generate consumer key prefix: %w", err)
	}
	secretBuf := make([]byte, consumerKeySecretBytes)
	if _, err := rand.Read(secretBuf); err != nil {
		return "", "", nil, fmt.Errorf("api: generate consumer key secret: %w", err)
	}
	prefixHex := hex.EncodeToString(prefixBuf)
	plaintext = ConsumerKeyPrefix + prefixHex + "_" + hex.EncodeToString(secretBuf)
	sum := sha256.Sum256([]byte(plaintext))
	return plaintext, prefixHex, sum[:], nil
}

// HashConsumerKey returns the SHA-256 of the FULL plaintext
// `ck_<prefix>_<secret>` (ADR-120 §D3). The prefix is part of the
// input, so a secret reused across two prefixes produces two
// different hashes. Lookup path: pgstore narrows to one row via the
// (app_id, prefix) composite index, then compares this hash.
func HashConsumerKey(plaintext string) []byte {
	sum := sha256.Sum256([]byte(plaintext))
	return sum[:]
}

// ValidConsumerKeyFormat reports whether s looks like a consumer
// key (ADR-120 / issue #975 item #5). Cheap pre-check before
// hitting the database. Prefix-disjoint from ValidAPIKeyFormat and
// ValidOIDCKeyFormat so the three checks never cross-match.
//
// Expected shape: `ck_` + 8 hex chars + `_` + 64 hex chars.
func ValidConsumerKeyFormat(s string) bool {
	if !strings.HasPrefix(s, ConsumerKeyPrefix) {
		return false
	}
	body := strings.TrimPrefix(s, ConsumerKeyPrefix)
	// body must be `<prefix-hex>_<secret-hex>` — find the underscore.
	idx := strings.IndexByte(body, '_')
	if idx != consumerKeyPrefixBytes*2 {
		return false
	}
	prefix := body[:idx]
	secret := body[idx+1:]
	if len(secret) != consumerKeySecretBytes*2 {
		return false
	}
	if _, err := hex.DecodeString(prefix); err != nil {
		return false
	}
	if _, err := hex.DecodeString(secret); err != nil {
		return false
	}
	return true
}

// HashToken returns the SHA-256 of arbitrary raw bytes. Login tokens
// (M7.5 magic link) are random 32-byte values — no API-key prefix —
// so the storage key is the SHA-256 of the raw token.
func HashToken(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return sum[:]
}

// ValidAPIKeyFormat reports whether s looks like one of our long-lived
// keys (cheap pre-check before hitting the database).
func ValidAPIKeyFormat(s string) bool {
	if !strings.HasPrefix(s, APIKeyPrefix) {
		return false
	}
	body := strings.TrimPrefix(s, APIKeyPrefix)
	if len(body) != apiKeyRandomBytes*2 {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}

// ValidOIDCKeyFormat reports whether s looks like an OIDC-derived
// short-lived bearer (ADR-101). Prefix-disjoint from ValidAPIKeyFormat
// so the two checks never cross-match. The middleware dispatches on
// this branch after ValidAPIKeyFormat returns false.
func ValidOIDCKeyFormat(s string) bool {
	if !strings.HasPrefix(s, APIKeyOIDCKeyPrefix) {
		return false
	}
	body := strings.TrimPrefix(s, APIKeyOIDCKeyPrefix)
	if len(body) != apiKeyRandomBytes*2 {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}

// ValidAgentRunTokenFormat reports whether s looks like a keyless CI run
// token (ADR-20261211105719).
func ValidAgentRunTokenFormat(s string) bool {
	body, ok := strings.CutPrefix(s, AgentRunTokenPrefix)
	if !ok || len(body) != apiKeyRandomBytes*2 {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}

// ValidDeployTokenFormat reports whether s has the registered deploy-token
// shape. It is a cheap prefix/hex check performed before a database lookup.
func ValidDeployTokenFormat(s string) bool {
	if !strings.HasPrefix(s, DeployTokenPrefix) {
		return false
	}
	body := strings.TrimPrefix(s, DeployTokenPrefix)
	if len(body) != apiKeyRandomBytes*2 {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}

// ValidPlatformTenantAccessTokenFormat cheaply checks the distinct,
// tenant-scoped control-plane bearer format before a database lookup.
func ValidPlatformTenantAccessTokenFormat(s string) bool {
	if !strings.HasPrefix(s, PlatformTenantAccessTokenPrefix) {
		return false
	}
	body := strings.TrimPrefix(s, PlatformTenantAccessTokenPrefix)
	if len(body) != platformTenantAccessTokenRandomBytes*2 {
		return false
	}
	_, err := hex.DecodeString(body)
	return err == nil
}

// ConstantTimeEqualHash compares two key hashes without leaking timing.
func ConstantTimeEqualHash(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

// API-key scopes (IAM-1, ADR-034 rev2). The first merge of the closed
// vocab (admin | read | write) was too coarse: granting `read` to a key
// gave the key every GET across the account surface (apps, usage,
// secrets audit, deployments), and `write` blocked the legitimate
// "deploy-only" CI key from reading the post-deploy logs it needed to
// gate a release. The fine-grained set below lets a customer mint a
// key that can only deploy (deploy:write), only read usage
// (usage:read), only read the app surface (apps:read), or only
// manage secrets (secrets:write) — without granting the other
// surfaces.
//
//	admin        — every action including billing, account deletion,
//	               key management.
//	apps:read    — GET /v1/apps, /v1/apps/{slug}, /v1/deployments,
//	               /v1/deployments/{id}, /v1/deployments/{id}/logs,
//	               /v1/apps/{slug}/instances, /v1/apps/{slug}/logs,
//	               /v1/apps/{slug}/secrets (list only), /v1/keys,
//	               /v1/audit-events, /v1/audit-events/{id} (app-scoped
//	               events only; admin reads the whole account),
//	               /v1/invocations, /v1/invocations/{id},
//	               /v1/delayed-tasks/{id}, /v1/account,
//	               /v1/crons, /v1/domains. /v1/account/export is
//	               admin-only (prod hunt r90).
//	deploy:write — POST/PATCH/DELETE on /v1/apps, /v1/apps/{slug},
//	               /v1/domains, /v1/crons, /v1/invocations/queues/*,
//	               /v1/delayed-tasks, /v1/account/restore,
//	               /v1/apps/{slug}/invoke, /v1/apps/{slug}/invoke/async,
//	               /v1/apps/{slug}/deployments, /v1/apps/{slug}/wake,
//	               /v1/apps/{slug}/park, /v1/apps/{slug}/rollback,
//	               /v1/apps/{slug}/rename.
//	secrets:write— PUT/DELETE /v1/apps/{slug}/secrets/{key}.
//	usage:read   — GET /v1/usage, /v1/usage/summary.
//	runs:read    — list and inspect account-scoped disposable executions.
//	runs:write   — submit and cancel executions; also admits run reads so an
//	               agent can observe work it submitted.
//	storage:manage — bucket lifecycle and per-bucket grant management.
//	storage:read   — object listing/GET signing with a bucket grant.
//	storage:write  — object deletion/PUT signing with a bucket grant.
//	github:manage  — customer GitHub installation status, sync, bind, and disconnect.
//
// `admin` implicitly satisfies every other scope check — the
// principalHasScope helper grants any-of. Session-cookie auth (Key ==
// nil) is implicitly admin: humans at the dashboard always have full
// access.
//
// The closed vocabulary is mirrored at the DB layer by migration
// 00046's api_keys_scopes_vocab_chk CHECK constraint (and widened by
// migration 00063 to admit env:read/env:write for issue #395), named
// api_keys_scopes_vocab_v2_chk since secrets:request
// (ADR-20261026195952) and api_keys_scopes_vocab_v3_chk since agent
// (ADR-20261029085359). The Go side is the first line; the constraint is
// the floor a typo cannot cross.
const (
	ScopeAdmin        = "admin"
	ScopeAppsRead     = "apps:read"
	ScopeDeployWrite  = "deploy:write"
	ScopeSecretsRead  = "secrets:read"
	ScopeSecretsWrite = "secrets:write"
	// ScopeSecretsRequest only opens one-time secret-entry pages for the
	// account's signed-in user (ADR-20261026174727, ADR-20261026195952). It
	// never writes or reads a secret value.
	ScopeSecretsRequest = "secrets:request"
	// ScopeAgent marks a key made for a headless agent (ADR-20261029085359).
	// Only such keys open the hosted management MCP server; the key's other
	// scopes decide its tools. It grants no API route by itself, never
	// combines with admin, and always carries apps:read.
	ScopeAgent     = "agent"
	ScopeUsageRead = "usage:read"
	// Runs credentials let unattended agents use disposable executions
	// without granting deployment or secret-management permissions.
	ScopeRunsRead  = "runs:read"
	ScopeRunsWrite = "runs:write"
	// Sandbox credentials let an agent use sandbox sessions and their
	// account kit without deploy authority (ADR-20261208082038);
	// sandboxes:write includes reads.
	ScopeSandboxesRead  = "sandboxes:read"
	ScopeSandboxesWrite = "sandboxes:write"
	// ScopeSandboxesIdentity starts and enters sessions that can mint OIDC
	// identity tokens (ADR-20261223213000). No other sandbox scope includes
	// it, and it grants no route on its own.
	ScopeSandboxesIdentity = "sandboxes:identity"
	// Build cache credentials let CI and agents share Turborepo results
	// without any other authority (ADR-20270101141700). build_cache:write
	// includes reads; give pull requests build_cache:read, so they cannot
	// change what main's builds reuse.
	ScopeBuildCacheRead  = "build_cache:read"
	ScopeBuildCacheWrite = "build_cache:write"
	// Issue #395 / ADR-045: env:read scopes the GET endpoint;
	// env:write scopes PUT/DELETE. Distinct codes from secrets:* so
	// the secret-quota bypass argument is closed — a customer can't
	// grant "secrets:write" through an env-var surface.
	ScopeEnvRead  = "env:read"
	ScopeEnvWrite = "env:write"
	// Issue #461 / ADR-062: registry_credentials:read scopes GET;
	// registry_credentials:write scopes PUT/DELETE. Distinct from
	// secrets:* / env:* because the resource is per-app Basic Auth
	// sealed at rest, not per-app env config — a customer who can
	// write env vars cannot write registry credentials without the
	// new scope, closing the quota-bypass path.
	ScopeRegistryCredentialsRead  = "registry_credentials:read"
	ScopeRegistryCredentialsWrite = "registry_credentials:write"
	// ADR-098 §D4: upstreams:write scopes POST/DELETE on
	// /v1/apps/{slug}/upstreams/{id}. Distinct from env:write
	// because the resource is a (kind, host, port) tuple — adding
	// or removing it doesn't touch the env surface. The Free-plan
	// gate (CodePlanDataUpstreamsNotAllowed) is independent of this
	// scope check (a Hobby customer without upstreams:write still
	// can't POST, and a Scale customer with only env:write still
	// can't POST upstreams).
	ScopeUpstreamsWrite = "upstreams:write"
	// ScopeMetricsWrite grants the ADR-202 custom-metric push. It is its
	// own scope rather than riding deploy:write because the caller is
	// usually NOT a deploy pipeline — it is a cron, a database trigger,
	// or the customer's own infrastructure, and that token should not be
	// able to ship code.
	ScopeMetricsWrite = "metrics:write"
	// Delayed-task scopes let an application or automation schedule and
	// inspect one-shot work without receiving the much broader deploy:write
	// permission. deploy:write remains accepted on these routes for backwards
	// compatibility with keys minted before the narrow scopes existed.
	ScopeDelayedTasksRead  = "delayed_tasks:read"
	ScopeDelayedTasksWrite = "delayed_tasks:write"
	// Producer keys can publish events or send queue messages without code
	// deployment authority. Existing deploy:write keys remain valid.
	ScopeEventsPublish = "events:publish"
	ScopeQueuesSend    = "queues:send"
	// ScopeAppsInvoke calls an app's functions through the API (sync and
	// async invoke) without deployment authority, for a service that only
	// triggers work. Existing deploy:write keys remain valid (2026-11-29
	// async review).
	ScopeAppsInvoke = "apps:invoke"
	// ScopeMarketCall calls the marketplace services the key's organization
	// enabled, and grants nothing else (ADR-20261224104108).
	ScopeMarketCall = "market:call"
	// Consumer keys can lease, ack, nack and extend pull-queue messages
	// (ADR-1140) without deployment authority.
	ScopeQueuesConsume = "queues:consume"
	// Object storage separates control-plane management from data-plane
	// access. Data-plane keys also need an explicit grant for the target
	// bucket; these scopes alone never expose a bucket.
	ScopeStorageManage         = "storage:manage"
	ScopeStorageRead           = "storage:read"
	ScopeStorageWrite          = "storage:write"
	ScopeManagedPostgresManage = "postgres:manage"
	ScopeManagedPostgresRead   = "postgres:read"
	// ScopeDataRead returns customer data: read-only SQL rows of managed
	// databases, queue and dead-letter message bodies, workflow inputs and
	// outputs (ADR-20261117215858, amended 2026-11-17). The *:read metadata
	// scopes never return those bodies.
	ScopeDataRead = "data:read"
	// Project-environment CI can read non-secret environment state and record
	// qualification without gaining deployment or secret access.
	ScopeProjectEnvironmentRead    = "project_environments:read"
	ScopeProjectEnvironmentQualify = "project_environments:qualify"
	// ScopeProtectedEnvironmentDirect lets an organization key whose role is
	// owner or admin change a protected project environment at once instead
	// of being held for approval. Only owners and admins may mint it.
	ScopeProtectedEnvironmentDirect = "protected_environments:direct"
	// ScopeGithubManage controls customer-facing GitHub installation and
	// repository binding operations. It is intentionally separate from
	// deploy:write so a CI key cannot silently take over a source-control
	// connection.
	ScopeGithubManage = "github:manage"
	// ScopePreviewsRead reads the PR preview status of one app and nothing
	// else. Only an OIDC exchange issues it (capability preview-read), bound
	// to that app, so pull request CI can wait for its preview without a
	// stored key (ADR-20261102203228). It is not in validScopes: no API key
	// carries it.
	ScopePreviewsRead = "previews:read"
	// ScopePreviewsVerify is issued only by OIDC and binds to a single PR preview app.
	ScopePreviewsVerify = "previews:verify"
	// ScopePreviewsRequest is minted only in an app-bound agent token.
	ScopePreviewsRequest = "previews:request"
	// ScopeLogsWindowRead is issued only to an app-bound OIDC bearer. It
	// permits one bounded runtime-log query, never tails or other read APIs.
	ScopeLogsWindowRead = "logs_window:read"
	// ScopeLogsRead is minted only as the sole scope of an app-bound token.
	// It is not in the account-key scope vocabulary.
	ScopeLogsRead = "logs:read"
	// Reserved for synthetic principals backed by platform_tenant_access_tokens.
	// They are deliberately excluded from validScopes and cannot be minted as
	// account-wide API-key scopes.
	ScopePlatformTenantUsageRead             = "platform_tenant:usage:read"
	ScopePlatformTenantStatementsRead        = "platform_tenant:statements:read"
	ScopePlatformTenantActivationRead        = "platform_tenant:activation:read"
	ScopePlatformTenantHostnamesManage       = "platform_tenant:hostnames:manage"
	ScopePlatformTenantCredentialsRead       = "platform_tenant:credentials:read"
	ScopePlatformTenantCredentialsManage     = "platform_tenant:credentials:manage"
	ScopePlatformTenantConsumersManage       = "platform_tenant:consumers:manage"
	ScopePlatformTenantInvocationsRead       = "platform_tenant:invocations:read"
	ScopePlatformTenantInvocationsManage     = "platform_tenant:invocations:manage"
	ScopePlatformTenantOperationsRead        = "platform_tenant:operations:read"
	ScopePlatformTenantOperationsManage      = "platform_tenant:operations:manage"
	ScopePlatformTenantEventsRead            = "platform_tenant:events:read"
	ScopePlatformTenantEventsManage          = "platform_tenant:events:manage"
	ScopePlatformTenantStoredWorkflowsRead   = "platform_tenant:stored_workflows:read"
	ScopePlatformTenantStoredWorkflowsManage = "platform_tenant:stored_workflows:manage"
	// ScopePlatformTenantPlanRead and ...PlanManage let a tenant see the
	// plans it may pick and change its own plan (ADR-20261219084814 §3).
	ScopePlatformTenantPlanRead   = "platform_tenant:plan:read"
	ScopePlatformTenantPlanManage = "platform_tenant:plan:manage"
	// ScopePlatformTenantHealthRead lets a tenant read its own health score,
	// without the owner's margin (ADR-20261220191127 §4).
	ScopePlatformTenantHealthRead = "platform_tenant:health:read"
	// ScopePlatformTenantAgentKeysManage lets a tenant store and remove its
	// own model provider keys for agents it buys (ADR-20261222164500 §5).
	ScopePlatformTenantAgentKeysManage = "platform_tenant:agents:keys"
	// The other agents scopes let a tenant see the agents its plan lists and
	// its own runs, start and cancel runs, and decide the approvals the
	// seller assigned to it (§8).
	ScopePlatformTenantAgentsRead    = "platform_tenant:agents:read"
	ScopePlatformTenantAgentsRun     = "platform_tenant:agents:run"
	ScopePlatformTenantAgentsApprove = "platform_tenant:agents:approve"
)

// PlatformTenantAgentScope reports whether scope is one a tenant token may
// carry for the agents the tenant buys.
func PlatformTenantAgentScope(scope string) bool {
	switch scope {
	case ScopePlatformTenantAgentKeysManage, ScopePlatformTenantAgentsRead, ScopePlatformTenantAgentsRun, ScopePlatformTenantAgentsApprove:
		return true
	}
	return false
}

// validScopes is the closed set of scope strings the API accepts. The
// order is not significant — callers can pass scopes in any order.
var validScopes = map[string]struct{}{
	ScopeAdmin:                      {},
	ScopeAppsRead:                   {},
	ScopeDeployWrite:                {},
	ScopeSecretsRead:                {},
	ScopeSecretsWrite:               {},
	ScopeSecretsRequest:             {},
	ScopeAgent:                      {},
	ScopeUsageRead:                  {},
	ScopeRunsRead:                   {},
	ScopeRunsWrite:                  {},
	ScopeSandboxesRead:              {},
	ScopeSandboxesWrite:             {},
	ScopeSandboxesIdentity:          {},
	ScopeBuildCacheRead:             {},
	ScopeBuildCacheWrite:            {},
	ScopeEnvRead:                    {},
	ScopeEnvWrite:                   {},
	ScopeRegistryCredentialsRead:    {},
	ScopeRegistryCredentialsWrite:   {},
	ScopeUpstreamsWrite:             {},
	ScopeMetricsWrite:               {},
	ScopeDelayedTasksRead:           {},
	ScopeDelayedTasksWrite:          {},
	ScopeEventsPublish:              {},
	ScopeQueuesSend:                 {},
	ScopeAppsInvoke:                 {},
	ScopeMarketCall:                 {},
	ScopeQueuesConsume:              {},
	ScopeStorageManage:              {},
	ScopeStorageRead:                {},
	ScopeStorageWrite:               {},
	ScopeManagedPostgresManage:      {},
	ScopeManagedPostgresRead:        {},
	ScopeDataRead:                   {},
	ScopeProjectEnvironmentRead:     {},
	ScopeProjectEnvironmentQualify:  {},
	ScopeGithubManage:               {},
	ScopeProtectedEnvironmentDirect: {},
}

// IsValidScope reports whether s is in the allowed scope vocabulary.
func IsValidScope(s string) bool {
	_, ok := validScopes[s]
	return ok
}

// ValidScopeNames lists every API key scope, sorted.
func ValidScopeNames() []string {
	out := make([]string, 0, len(validScopes))
	for s := range validScopes {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// NormalizeCreateKeyScopes validates + defaults + dedupes the requested
// scopes for POST /v1/keys and the CLI exchange path.
//
//	empty   → [admin] (legacy default — preserve current behavior
//	          for SDK callers that have not yet learned about scopes).
//	unknown → error (wrap with %w so handlers can map the error to
//	          a 400 invalid_scope).
//	duplicates → collapsed; order preserved as-given.
//
// Single source of truth: every caller that mints an api_key row
// (handlers_ext.go::createKey, handlers_cli_auth.go::exchangeCliAuthCode)
// funnels through this helper so the DB CHECK constraint added in
// migration 00044 is the only remaining validation surface.
func NormalizeCreateKeyScopes(requested []string) ([]string, error) {
	if len(requested) == 0 {
		return []string{ScopeAdmin}, nil
	}
	seen := make(map[string]struct{}, len(requested))
	out := make([]string, 0, len(requested))
	for _, s := range requested {
		if !IsValidScope(s) {
			// Name the valid scopes: "unknown scope \"invoke\"" left the
			// caller guessing (prod 2026-11-15).
			return nil, fmt.Errorf("unknown scope %q; valid scopes: %s", s, strings.Join(ValidScopeNames(), ", "))
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if _, agent := seen[ScopeAgent]; agent {
		// An agent key is never an admin key, and it can always inspect:
		// the MCP server's tools all start there (ADR-20261029085359).
		if _, admin := seen[ScopeAdmin]; admin {
			return nil, fmt.Errorf("scope %q cannot be combined with %q", ScopeAgent, ScopeAdmin)
		}
		if _, read := seen[ScopeAppsRead]; !read {
			out = append(out, ScopeAppsRead)
		}
	}
	return out, nil
}

// Pre-baked per-route scope sets for the common patterns in
// cmd/apid/server.go. Adding a new route should pick one of these
// named shapes; the literal scope-list form is reserved for routes
// that need an unusual combination. Tenant-self sets are the exception:
// they contain no admin fallback and are reserved for synthetic tenant tokens.
//
// For account routes, admin is included because principalHasScope uses
// any-of semantics. A non-admin account key must carry another scope in
// the set to be allowed.
var (
	// ScopesAdminOnly: route is destructive/privileged — only admin
	// keys (and session cookies, which are implicitly admin) pass.
	ScopesAdminOnly = []string{ScopeAdmin}

	// ScopesReadSurface: any read across the account's apps,
	// deployments, usage, audit, secrets-list, and config surface.
	// Granted by admin or apps:read.
	ScopesReadSurface = []string{ScopeAdmin, ScopeAppsRead}

	// ScopesRunsReadSurface preserves apps:read compatibility while allowing
	// a purpose-built runs:read key to inspect executions; runs:write also
	// includes reads so an agent can inspect work it submitted.
	ScopesRunsReadSurface = []string{ScopeAdmin, ScopeAppsRead, ScopeRunsRead, ScopeRunsWrite}

	// ScopesRunsWriteSurface retains deploy:write compatibility and allows a
	// purpose-built runs:write key to submit or cancel disposable executions.
	ScopesRunsWriteSurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeRunsWrite}

	// ScopesSandboxesReadSurface and ScopesSandboxesWriteSurface are the
	// sandbox session routes and their account kit (ADR-20261208082038).
	// They keep apps:read and deploy:write compatibility.
	ScopesSandboxesReadSurface  = []string{ScopeAdmin, ScopeAppsRead, ScopeSandboxesRead, ScopeSandboxesWrite}
	ScopesSandboxesWriteSurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeSandboxesWrite}

	// ScopesSandboxesIdentitySurface is needed on top of the write surface
	// for a session with an OIDC identity (ADR-20261223213000).
	ScopesSandboxesIdentitySurface = []string{ScopeAdmin, ScopeSandboxesIdentity}

	// ScopesBuildCacheReadSurface and ScopesBuildCacheWriteSurface are the
	// build cache routes (ADR-20270101141700). deploy:write is left out of
	// the write surface on purpose: writing the cache decides what later
	// builds ship.
	ScopesBuildCacheReadSurface  = []string{ScopeAdmin, ScopeBuildCacheRead, ScopeBuildCacheWrite}
	ScopesBuildCacheWriteSurface = []string{ScopeAdmin, ScopeBuildCacheWrite}

	// ScopesDeploymentReadSurface: read one deployment by opaque ID.
	// deploy:write is admitted so a least-privilege CI token can poll the
	// deployment it just created without receiving account-wide apps:read.
	ScopesDeploymentReadSurface = []string{ScopeAdmin, ScopeAppsRead, ScopeDeployWrite}

	// ScopesPreviewStatusReadSurface: read a PR preview's status
	// (GET /v1/preview/{slug} and its environment). deploy:write is admitted
	// as for deployment reads, and previews:read is the preview-read OIDC
	// bearer's only scope (ADR-20261102203228).
	ScopesPreviewStatusReadSurface = []string{ScopeAdmin, ScopeAppsRead, ScopeDeployWrite, ScopePreviewsRead}

	// ScopesDeployTargetReadSurface: read the app a deploy targets
	// (GET /v1/apps/{slug}). Every CLI deploy reads its app first, so
	// deploy:write is admitted for the same reason as above: a deploy
	// token, a GitHub Actions OIDC bearer or a deploy:write key can deploy
	// without account-wide apps:read. It reveals nothing new: deploy:write
	// can already PATCH the app, which answers the same document, and a
	// deploy token stays bound to its own app (ADR-20261031162858).
	ScopesDeployTargetReadSurface = []string{ScopeAdmin, ScopeAppsRead, ScopeDeployWrite}

	// ScopesUsageReadSurface: the two narrow usage endpoints.
	// Granted by admin or usage:read.
	ScopesUsageReadSurface = []string{ScopeAdmin, ScopeUsageRead}

	// ScopesSecretsWriteSurface: PUT/DELETE on
	// /v1/apps/{slug}/secrets/{key}. Granted by admin or
	// secrets:write.
	ScopesSecretsWriteSurface = []string{ScopeAdmin, ScopeSecretsWrite}
	// ScopesSecretRequestSurface opens secret-entry pages and reads their
	// status; secrets:write still allows both.
	ScopesSecretRequestSurface = []string{ScopeAdmin, ScopeSecretsWrite, ScopeSecretsRequest}

	// ScopesAppForkSecretsSurface: POST /v1/apps/{slug}/forks (ADR-732).
	// A fork copies production memory, secrets included, so the route
	// requires this surface in addition to ScopesDeployWriteSurface.
	// Granted by admin or secrets:read.
	ScopesAppForkSecretsSurface = []string{ScopeAdmin, ScopeSecretsRead}

	// ScopesAIContentReadSurface: GET
	// /v1/outbound/integrations/{integration}/ai-requests/{request}/content
	// (ADR 20261027132936). Captured prompts and answers can hold personal
	// data, so reading them is granted by admin or secrets:read.
	ScopesAIContentReadSurface = []string{ScopeAdmin, ScopeSecretsRead}

	// ScopesEnvWriteSurface: PUT/DELETE on /v1/apps/{slug}/env/{key}
	// (issue #395 / ADR-045). Granted by admin or env:write.
	// NOT MFA-gated because env vars are explicitly non-sensitive
	// runtime config (see handlers_env.go file header for the
	// trust-model rationale + ADR-045 §Decision).
	ScopesEnvWriteSurface = []string{ScopeAdmin, ScopeEnvWrite}

	// ScopesUpstreamWriteSurface: PUT/DELETE on
	// /v1/apps/{slug}/upstreams/{id} (ADR-098 §D4). Granted by
	// admin or upstreams:write. NOT MFA-gated because the explicit
	// POST only adds a hint — it does NOT alter what data leaves
	// the cluster (the env-classifier's inferred path is the
	// authoritative source). The Free-plan gate (402
	// CodePlanDataUpstreamsNotAllowed) is independent of this
	// scope check.
	ScopesUpstreamWriteSurface = []string{ScopeAdmin, ScopeUpstreamsWrite}

	// ScopesMetricsWriteSurface: PUT/DELETE on
	// /v1/apps/{slug}/metrics/{name} (ADR-202). Granted by admin or
	// metrics:write. NOT MFA-gated: a pushed gauge is non-sensitive
	// runtime telemetry on the same trust model as env vars, and the
	// pusher is typically unattended automation that cannot satisfy MFA.
	ScopesMetricsWriteSurface = []string{ScopeAdmin, ScopeMetricsWrite}

	// ScopesTracesWriteSurface: POST /v1/otel/v1/traces, the customer
	// OTLP trace ingest (ADR-127 PR-D). Pushed spans are telemetry on
	// metrics:write's trust model; deploy:write stays accepted for keys
	// minted before ingest checked scopes, as on the events and queue
	// producer routes. A read-only key cannot write traces.
	ScopesTracesWriteSurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeMetricsWrite}

	// Delayed-task routes retain deploy:write/apps:read compatibility while
	// allowing unattended schedulers to use a purpose-built credential.
	// Write includes read so a producer can inspect or cancel work it created.
	ScopesDelayedTasksReadSurface  = []string{ScopeAdmin, ScopeAppsRead, ScopeDeployWrite, ScopeDelayedTasksRead, ScopeDelayedTasksWrite}
	ScopesDelayedTasksWriteSurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeDelayedTasksWrite}
	ScopesEventsPublishSurface     = []string{ScopeAdmin, ScopeDeployWrite, ScopeEventsPublish}
	ScopesQueuesSendSurface        = []string{ScopeAdmin, ScopeDeployWrite, ScopeQueuesSend}
	// ScopesAppsInvokeSurface: POST /v1/apps/{slug}/invoke and
	// /invoke/async. Polling an async result stays on the read surface.
	ScopesAppsInvokeSurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeAppsInvoke}
	// ScopesMarketCallSurface: calls through the market host.
	ScopesMarketCallSurface    = []string{ScopeAdmin, ScopeMarketCall}
	ScopesQueuesConsumeSurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeQueuesConsume}

	// ScopesRegistryCredentialsReadSurface: GET on
	// /v1/apps/{slug}/registry-credentials (issue #461 / ADR-062).
	// Granted by admin or registry_credentials:read. The password is
	// never returned (AppRegistryCredentialResponse has no Password
	// field), so reading is non-sensitive.
	ScopesRegistryCredentialsReadSurface = []string{ScopeAdmin, ScopeRegistryCredentialsRead}

	// ScopesRegistryCredentialsWriteSurface: PUT/DELETE on
	// /v1/apps/{slug}/registry-credentials (issue #461 / ADR-062).
	// Granted by admin or registry_credentials:write. The handler
	// chain is authLimited → requireMFA → requireScope → handler — the
	// MFA gate is mandatory because PUT replaces a credential that
	// gates a customer's ability to deploy private images.
	ScopesRegistryCredentialsWriteSurface = []string{ScopeAdmin, ScopeRegistryCredentialsWrite}

	// ScopesDeployWriteSurface: every deploy/mutate action except
	// secrets and key/admin operations. Granted by admin or
	// deploy:write.
	ScopesDeployWriteSurface = []string{ScopeAdmin, ScopeDeployWrite}

	// Object-storage route surfaces. Admin remains the universal escape
	// hatch; session-cookie principals are implicitly admin in requireScope.
	ScopesStorageManageSurface = []string{ScopeAdmin, ScopeStorageManage}
	ScopesStorageReadSurface   = []string{ScopeAdmin, ScopeStorageRead}
	// ScopesStorageBindingReadSurface reads compute-binding metadata (never a
	// credential), so a least-privilege CI key can run `app binding check`.
	ScopesStorageBindingReadSurface        = []string{ScopeAdmin, ScopeStorageManage, ScopeStorageRead}
	ScopesStorageWriteSurface              = []string{ScopeAdmin, ScopeStorageWrite}
	ScopesStorageListSurface               = []string{ScopeAdmin, ScopeStorageManage, ScopeStorageRead, ScopeStorageWrite}
	ScopesManagedPostgresManageSurface     = []string{ScopeAdmin, ScopeManagedPostgresManage}
	ScopesManagedPostgresReadSurface       = []string{ScopeAdmin, ScopeManagedPostgresRead}
	ScopesDataReadSurface                  = []string{ScopeAdmin, ScopeDataRead}
	ScopesProjectEnvironmentReadSurface    = []string{ScopeAdmin, ScopeAppsRead, ScopeProjectEnvironmentRead}
	ScopesProjectEnvironmentQualifySurface = []string{ScopeAdmin, ScopeDeployWrite, ScopeProjectEnvironmentQualify}
	ScopesGithubManageSurface              = []string{ScopeAdmin, ScopeGithubManage}
	// Tenant-self scopes are intentionally not satisfied by account admin keys.
	ScopesPlatformTenantUsageReadSurface         = []string{ScopePlatformTenantUsageRead}
	ScopesPlatformTenantStatementsReadSurface    = []string{ScopePlatformTenantStatementsRead}
	ScopesPlatformTenantActivationReadSurface    = []string{ScopePlatformTenantActivationRead}
	ScopesPlatformTenantHostnamesManageSurface   = []string{ScopePlatformTenantHostnamesManage}
	ScopesPlatformTenantCredentialsReadSurface   = []string{ScopePlatformTenantCredentialsRead}
	ScopesPlatformTenantCredentialsManageSurface = []string{ScopePlatformTenantCredentialsManage}
	ScopesPlatformTenantConsumersManageSurface   = []string{ScopePlatformTenantConsumersManage}
)
