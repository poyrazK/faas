/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AfterRestoreHook } from './AfterRestoreHook.js';
import type { AppDeploySettingsCondition } from './AppDeploySettingsCondition.js';
import type { BeforeCheckpointHook } from './BeforeCheckpointHook.js';
import type { DeclaredRoute } from './DeclaredRoute.js';
import type { FunctionImage } from './FunctionImage.js';
import type { PreAuthRateLimitConfig } from './PreAuthRateLimitConfig.js';
import type { ProfilingConfig } from './ProfilingConfig.js';
import type { PublicAuthBlock } from './PublicAuthBlock.js';
import type { ResourceProfile } from './ResourceProfile.js';
import type { RetryPolicyDTO } from './RetryPolicyDTO.js';
import type { ScalingPolicy } from './ScalingPolicy.js';
import type { ServiceCallerScopes } from './ServiceCallerScopes.js';
import type { ServiceReliabilityPolicies } from './ServiceReliabilityPolicies.js';
import type { ServiceReplicas } from './ServiceReplicas.js';
import type { TracingConfig } from './TracingConfig.js';
import type { WarmupHook } from './WarmupHook.js';
import type { WorkerScaling } from './WorkerScaling.js';
/**
 * Partial update — every field is optional; omitted fields are unchanged.
 */
export type UpdateAppRequest = {
  deploy_settings_condition?: AppDeploySettingsCondition;
  profiling?: ProfilingConfig;
  tracing?: TracingConfig;
  /**
   * Change the app's public edge exposure. Omit for no change; internal visibility is available on every plan.
   */
  visibility?: 'public' | 'internal';
  /**
   * Standalone target policy. Omit to keep unchanged, [] to deny all, an array to replace, or null to restore same-account access. Project-managed and preview apps reject this PATCH.
   */
  allowed_service_callers?: any[] | null;
  /**
   * Replace the environments whose deployments accept private calls from sandbox sessions that name this app. Omit or null to keep unchanged; [] accepts none.
   */
  sandbox_caller_environments?: any[] | null;
  /**
   * Replace the environments whose deployments accept private calls from the account's hosted agents that name this app. Omit or null to keep unchanged; [] accepts none.
   */
  agent_caller_environments?: any[] | null;
  /**
   * Replace the environments whose deployments accept private calls from platform tenants' sandbox sessions that name this app. Omit or null to keep unchanged; [] accepts none.
   */
  tenant_sandbox_caller_environments?: any[] | null;
  /**
   * Replace the environments whose code may connect to sandbox sessions that let this app in with private.callers. Omit or null to keep unchanged; [] allows none.
   */
  sandbox_target_environments?: any[] | null;
  /**
   * Replace standalone target-side per-caller method/path grants. Omit to keep unchanged, null to clear, or an object (including {}) to replace. Project-managed and preview apps reject this PATCH.
   */
  allowed_service_call_scopes?: (ServiceCallerScopes | null);
  /**
   * Replace standalone outbound target app slugs. Omit or null to keep unchanged; [] clears all bindings. Project-managed and preview apps reject non-null changes.
   */
  service_binding_targets?: any[] | null;
  /**
   * Replace standalone dependency timeout and retry policies. Omit to keep unchanged; null or {} clears. Project-managed and preview apps reject this PATCH.
   */
  service_reliability?: (ServiceReliabilityPolicies | null);
  /**
   * Set standalone caller authorization. Omit or null to keep unchanged; account restores same-account reachability; declared enforces the bound target list. Project-managed and preview apps reject non-null changes.
   */
  service_binding_policy?: 'account' | 'declared';
  /**
   * Set standalone canonical service URL scheme. Omit or null to keep unchanged; http restores the legacy endpoint and https selects the private `.internal` alias. Project-managed and preview apps reject non-null changes.
   */
  service_binding_transport?: 'http' | 'https';
  ram_mb?: number | null;
  /**
   * Sustained CPU allowance per instance. Omit for no change.
   */
  cpu_millicores?: 250 | 500 | 1000;
  /**
   * Named memory/CPU profile. Omit for no change; explicit ram_mb or cpu_millicores must agree with the selected profile.
   */
  resource_profile?: (ResourceProfile | null);
  idle_timeout_s?: number | null;
  max_concurrency?: number | null;
  /**
   * Lifecycle contract for the app. Omit for no change; service/worker/job are plan-gated.
   */
  execution_mode?: 'request' | 'service' | 'worker' | 'job';
  /**
   * Restart behavior for the workload. Omit for no change.
   */
  restart_policy?: 'no' | 'on-failure' | 'always' | 'unless-stopped';
  /**
   * Set a restore callback for request or service apps. Omit to preserve; an empty object clears it.
   */
  after_restore?: AfterRestoreHook;
  /**
   * Set a terminal init snapshot callback for request or service apps. Omit to preserve; an empty object clears it.
   */
  before_checkpoint?: BeforeCheckpointHook;
  /**
   * Set the path a deployment's first init snapshot is primed with. Omit to preserve; an empty path clears it.
   */
  warmup?: WarmupHook;
  /**
   * When the platform may pause the app's VM: between_requests pauses it between requests and freezes it at the idle timeout, when_idle freezes it at the idle timeout, never parks it as before. Omitted uses the default: between_requests for functions, when_idle for request-mode apps. Worker, service and job execution modes accept only never. Omit to preserve; an empty string restores the default.
   */
  pause?: 'between_requests' | 'when_idle' | 'never' | '';
  /**
   * Automatic issue capture: auto loads a small hook into Node and Python apps so that unhandled framework errors, and exceptions deliberately raised with a 5xx status, open Gregale Issues without code. Events carry the route pattern, status, request and trace IDs and the hosts the request called, never URLs, headers, bodies or user data. Omit to preserve. auto applies from the next deployment; off also refuses events from running instances at once.
   */
  issue_capture?: 'auto' | 'off';
  /**
   * Upper bound on time-to-ready in seconds. Omit for no change; 0 uses the plan default.
   */
  startup_deadline_s?: number | null;
  /**
   * Upper bound on worker or service shutdown draining time in seconds before SIGKILL. Omit for no change; 0 uses the mode/plan default.
   */
  stop_grace_period_s?: number | null;
  /**
   * Signal sent to initiate graceful stop (e.g. SIGTERM, SIGINT, SIGQUIT, SIGHUP, SIGUSR1, SIGUSR2). Omit for no change.
   */
  stop_signal?: string | null;
  /**
   * Maximum consecutive restart attempts. Omit for no change; 0 uses the plan default.
   */
  max_retries?: number | null;
  /**
   * Replace the app-level invocation retry default. Omit for no change; an empty object clears it.
   */
  retry_policy?: (RetryPolicyDTO | null);
  /**
   * Per-app request wall-clock timeout in seconds. 0 inherits the plan/type default.
   */
  request_timeout_s?: number | null;
  /**
   * Changes how many requests one Node or Python function worker serves at once. 0 or 1 restores one request per worker; capped by the plan's concurrency_per_vm. Existing functions pick up the change on their next deploy.
   */
  function_concurrency?: number | null;
  function_image?: FunctionImage;
  /**
   * Replaces the names a function's typed client may call and their app slugs; {} clears them. Takes effect on the next deploy as GREGALE_FUNCTIONS. Function apps only.
   */
  function_callables?: any | null;
  /**
   * Replaces the JSON Schema an SDK functions client's calls to this function are checked against; {} clears it. Takes effect on the next deploy. Function apps only.
   */
  function_input_schema?: any | null;
  /**
   * Runtime override for the app-wide edge rate-limit refill rate. 0 restores the plan default; positive values may only tighten the plan ceiling. Does not create a deployment.
   */
  request_rate_limit_rps?: number | null;
  /**
   * Runtime override for the app-wide edge rate-limit burst capacity. 0 restores the plan default; positive values may only tighten the plan ceiling. Does not create a deployment.
   */
  request_rate_limit_burst?: number | null;
  /**
   * Full replacement of the service replica policy. Omit for no change.
   */
  service_replicas?: ServiceReplicas;
  /**
   * Full replacement of the worker replica scaling policy. Omit for no change.
   */
  worker_replicas?: WorkerScaling;
  /**
   * Replace the app-owned listener declaration. Omit for no change; an empty array clears it. Named TCP listeners use the `<slug>--port-<name>.<domain>` hostname form; UDP remains guest-only.
   */
  ports?: any[] | null;
  /**
   * Replace the per-app base64-encoded favicon; an empty value clears it. Omit for no change.
   */
  favicon?: string | null;
  /**
   * Replace the per-app robots.txt body; an empty value restores the allow-all default. Omit for no change.
   */
  robots_txt?: string | null;
  /**
   * Opt into waking a parked app for HEAD /. Omit for no change.
   */
  head_wakes?: boolean | null;
  /**
   * Policy for known monitor/crawler requests. Omit for no change.
   */
  crawler_policy?: 'wake' | 'cached' | 'block';
  /**
   * Replace the pre-auth source limit; set mode=off to disable. Omit or send null for no change.
   */
  pre_auth_rate_limit?: (PreAuthRateLimitConfig | null);
  /**
   * Monitor-facing health path. Omit for no change; empty resets to /healthz.
   */
  health_path?: string | null;
  /**
   * Allow health probes to wake the app. Omit for no change; Pro/Scale only when true.
   */
  health_path_wakes?: boolean | null;
  /**
   * Toggle best-effort cookie-based routing to the same running instance. Omit for no change.
   */
  session_affinity?: boolean | null;
  /**
   * Replace the rollout-affinity cookie name; an empty string disables it. Omit for no change.
   */
  version_affinity_cookie?: string | null;
  /**
   * Toggle edge-issued rollout-affinity cookie. Mutually exclusive with version_affinity_cookie; omit for no change.
   */
  version_affinity_managed_cookie?: boolean | null;
  /**
   * Set the revision pin window in seconds; zero disables future retention. Omit for no change.
   */
  revision_pin_ttl_seconds?: number | null;
  /**
   * Preview. Keep serving browser tabs opened before a deploy from the release they loaded, for revision_pin_ttl_seconds; turning it on sets 24 hours when that is 0. Needs max_concurrency 2 or more. Omit for no change.
   */
  old_tab_protection?: boolean | null;
  /**
   * Preview. warn shows risky new SQL migrations and deploys; block refuses the deploy. Omit for no change.
   */
  migration_check?: 'warn' | 'block';
  /**
   * Preview. warn shows them and deploys; block refuses the deploy. Omit for no change.
   */
  api_change_check?: 'warn' | 'block';
  /**
   * Set the default rollout for production releases. Omit for no change.
   */
  release_policy?: 'safe' | 'fast' | 'immediate';
  /**
   * Replace the paths the default rollout probe checks. An empty list restores /. Omit for no change.
   */
  release_probe_paths?: any[] | null;
  min_instances?: number | null;
  /**
   * v4 or v6 CIDR allowlist; empty array clears to chain-default-accept.
   */
  egress_allowlist?: Array<string>;
  /**
   * Replaces the app's extra TCP egress ports. Pro and Scale only, capped per plan. SMTP, remote-administration, SMB, IRC, well-known mining and DNS ports are refused; 80 and 443 are always allowed and are dropped from the stored list. An empty array clears the extra ports.
   */
  egress_ports?: Array<number>;
  /**
   * Per-instance RPS target for the reactive scale-up trigger. 0 = disable. Hobby/Pro/Scale only. Values < 0 are 422 invalid_autoscale_target_rps.
   */
  autoscale_target_rps?: number | null;
  /**
   * Per-instance CPU% target (1..100, 0 = disable) for the reactive scale-up trigger. Pro/Scale only. Values outside [1, 100] (other than 0) are 422 invalid_autoscale_target_cpu_pct.
   */
  autoscale_target_cpu_pct?: number | null;
  /**
   * Per-app streaming flag. Omitted → no change. Free PATCHing true is 403 plan_streaming_not_allowed.
   */
  streaming_enabled?: boolean | null;
  /**
   * Per-app raw-bytes Upgrade bridge flag. Omitted → no change. Free PATCHing true is 403 plan_websocket_not_allowed.
   */
  websocket_enabled?: boolean | null;
  /**
   * Per-app per-route observability flag. Omitted → no change. Free PATCHing true is 403 plan_route_metrics_not_allowed.
   */
  route_metrics_enabled?: boolean | null;
  /**
   * Enable or disable gateway-side rejection of paths not declared by the app. Enabling requires declared_routes or an imported OpenAPI document.
   */
  only_allow_declared_routes?: boolean | null;
  /**
   * Replace the explicit route contract. An empty array clears it and makes the gateway use the imported OpenAPI document.
   */
  declared_routes?: Array<DeclaredRoute>;
  /**
   * Coarse per-app maintenance toggle. Omitted → no change. PATCH true pins the app for maintenance (every request 503 + Retry-After); PATCH false restores normal handling. Free-tier allowed; no plan gate. The apps_maintenance_mode_notify trigger fires pg_notify on flip.
   */
  maintenance_mode?: boolean | null;
  /**
   * Per-app wire-protocol selector. Closed set {http1, http2, grpc}. Omit for no change; set explicitly to opt in (http2/grpc) or reset to 'http1'. Free customers PATCHing 'grpc' are rejected with 403 plan_app_protocol_grpc_not_allowed.
   */
  app_protocol?: 'http1' | 'http2' | 'grpc';
  /**
   * Per-app scaling policy. Omitted → no change. Non-null → atomic full-overwrite of the jsonb column.
   */
  scaling_policy?: (null | ScalingPolicy);
  /**
   * DEPRECATED on this surface. The customer PATCH /v1/apps/{slug} endpoint silently drops require_signed; the operator endpoint PATCH /v1/apps/{slug}/security is the only path that flips the flag. The field is parsed for backwards compatibility but never persisted from this endpoint.
   */
  require_signed?: boolean | null;
  /**
   * Per-app two-tier snapshot flag. Omitted → no change. PATCH-true on Free/Hobby is rejected with 403 plan_warm_snapshot_not_allowed.
   */
  warm_snapshot_enabled?: boolean | null;
  /**
   * Per-app request-count threshold for warm-tier capture. Range [1, 100]. Omitted → no change.
   */
  warm_snapshot_min_requests?: number | null;
  /**
   * Per-app time-since-first-ready threshold for warm-tier capture, milliseconds. Range [100, 60000]. Omitted → no change.
   */
  warm_snapshot_min_ms?: number | null;
  /**
   * Desired paused warm-pool size. Omitted → no change; zero explicitly disables the pool. Non-zero values require Hobby+ and may not exceed max_concurrency.
   */
  warm_pool_size?: number | null;
  /**
   * Per-app eviction tier. 'best_effort' (default) keeps the pre-#475 LRU-by-last_request_at reaper behaviour; 'reserved' protects the app from cross-account RAM-pressure eviction (every best_effort candidate is drained before any reserved is parked). Plan-gated upstream: Free PATCH 'reserved' returns 402 plan_eviction_priority_reserved_not_allowed. Per-account cap (Hobby 1, Pro 2, Scale 4): 422 plan_eviction_priority_reserved_quota when exhausted. Omitted → no change.
   */
  eviction_priority?: 'best_effort' | 'reserved';
  /**
   * Per-deployment token-gate flag. Omitted → no change. PATCH-true on Free/Hobby is rejected with 403 plan_require_authn_not_allowed.
   */
  require_authn?: boolean | null;
  /**
   * End-customer credential policy for this app. Omit for no change; optional accepts anonymous requests, required mandates a valid consumer key.
   */
  consumer_auth_mode?: 'optional' | 'required';
  /**
   * Require verified platform tenant identity on app traffic. Omit for no change; true requires a linked consumer key, verified tenant surface, or opted-in JWT rule. Available on Hobby and above.
   */
  platform_tenant_required?: boolean | null;
  /**
   * Per-app public-URL auth configuration. Omitted → no change. When present, mode is the closed enum {open, bearer, basic}; basic_user + basic_pass are required when mode='basic' and the API seal step encrypts them under the APP_BASIC_AUTH secretbox namespace before persistence.
   */
  public_auth?: (null | PublicAuthBlock);
  /**
   * Per-app preferred spill target for cross-node pressure rebalance. Wire form is the human-readable compute_nodes.name; the API resolves to UUID server-side. Tri-state: omitted → no change; empty string → clear (back to A9 fallback); non-empty → resolve name → UUID via Store.ComputeNodeByName and persist the UUID. 404 on unknown name; 422 on inactive node.
   */
  overflow_node?: string | null;
  cors_default_enabled?: boolean | null;
  cors_default_origins?: Array<string>;
  /**
   * Apply only if the locked app service settings still match this fingerprint. Supported only for app-level service-only updates; returns 409 on conflict. Omit for the existing unguarded behavior.
   */
  expected_service_binding_fingerprint?: string;
};

