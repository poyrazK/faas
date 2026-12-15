/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComposeHealthcheck } from './ComposeHealthcheck.js';
import type { ComposeProcess } from './ComposeProcess.js';
import type { ComposeResources } from './ComposeResources.js';
import type { ContainerOptions } from './ContainerOptions.js';
import type { HostEntry } from './HostEntry.js';
import type { PlanDetectedBy } from './PlanDetectedBy.js';
import type { PlanSourceHost } from './PlanSourceHost.js';
import type { PreviewServiceCallsPolicy } from './PreviewServiceCallsPolicy.js';
import type { SecretFile } from './SecretFile.js';
import type { ServiceBindingPolicy } from './ServiceBindingPolicy.js';
import type { ServiceBindingTransport } from './ServiceBindingTransport.js';
import type { ServiceCallerScopes } from './ServiceCallerScopes.js';
import type { ServiceReliabilityPolicies } from './ServiceReliabilityPolicies.js';
import type { Ulimit } from './Ulimit.js';
import type { WorkloadUses } from './WorkloadUses.js';
/**
 * One discovered unit of work. Mirrors reposcan.Workload.
 */
export type PlanWorkload = {
  /**
   * Reviewed public HTTPS base URL derived from this app allocation and installation domain. Absent when wildcard app URLs are disabled.
   */
  public_url?: string;
  /**
   * Public URL auth the app will have after apply (bearer, basic, ...), from the existing app or the plan default for a new app. Omitted when the URL accepts anonymous requests.
   */
  public_auth_mode?: string;
  /**
   * Reviewed Gregale app name. Repository name, dependencies and configuration keys retain their original identity. Present for migration scans, existing allocations, and new workloads whose name cannot be a slug, which get the project-prefixed name.
   */
  app_slug?: string;
  name: string;
  /**
   * Requested customer identity policy from Compose x-gregale-platform-tenant-required or the request override. Omitted preserves existing app policy; new apps default to false.
   */
  platform_tenant_required?: boolean;
  /**
   * Present when the app is or will be internal (no public route): an existing internal app, or a new Compose service without `ports:`. Omitted means public.
   */
  visibility?: 'internal';
  /**
   * Declared access to the service's public URL (`x-gregale-access` in Compose or `project.services.<name>.access` in gregale.yaml): `public` needs no Gregale API key, `key` needs one. Every production deploy applies it. Omitted when the source declares none.
   */
  access?: 'public' | 'key';
  /**
   * Effective build context inside the uploaded repository archive. Workspace manifests and sibling packages remain available outside this directory.
   */
  root_dir: string;
  dockerfile?: string;
  /**
   * Normalized prebuilt OCI image for a workload without build. Tags are resolved and pinned by the image worker before materialization; stateful images remain managed requirements. Image deployments return a deployment_id without a build_id.
   */
  image?: string;
  /**
   * local_upload when `gregale deploy --local-images` supplies this service's image from local Docker: it is neither built in a builder VM nor pulled from a registry.
   */
  image_source?: 'local_upload';
  /**
   * Compose healthcheck override for prebuilt image workloads, captured per deployment.
   */
  image_healthcheck?: ComposeHealthcheck;
  /**
   * Compose entrypoint, user, working_dir and stop overrides for prebuilt image workloads, captured per deployment.
   */
  image_process?: ComposeProcess;
  /**
   * Dockerfile stage a source-built Compose service builds (build.target). Omitted builds the final stage.
   */
  build_target?: string;
  /**
   * Names of the Compose build.args passed to the Dockerfile build, sorted. Values are not returned.
   */
  build_args?: Array<string>;
  /**
   * The cmd/<name> main package this service builds from the root of a Go module with several commands.
   */
  go_command?: string;
  /**
   * Compose secrets written to /run/secrets.
   */
  secret_files?: Array<SecretFile>;
  /**
   * SHA-256 identifying the Compose configs written into the service's filesystem, without their content. Omitted when it has none.
   */
  config_files_sha256?: string;
  /**
   * The service's Compose hostname, which its guest uses. Omitted when it declares none.
   */
  hostname?: string;
  /**
   * The service's Compose extra_hosts, added to its guest's /etc/hosts.
   */
  extra_hosts?: Array<HostEntry>;
  /**
   * The service's Compose ulimits, set on its app process.
   */
  ulimits?: Array<Ulimit>;
  container_options?: ContainerOptions;
  resources?: ComposeResources;
  command: Array<string>;
  /**
   * Compose service dependencies. The apply path validates the graph, deploys in dependency order, and injects GREGALE_SERVICE_<NAME>_URL plus GREGALE_SERVICE_<NAME>_HTTPS_URL for workload dependencies.
   */
  depends_on?: Array<string>;
  /**
   * Explicit Compose dependency conditions. service_started retains admission ordering; service_healthy gates release on the captured same-project, same-environment dependency deployment.
   */
  depends_on_conditions?: Record<string, 'service_started' | 'service_healthy'>;
  uses?: WorkloadUses;
  /**
   * Command the service runs once before each of its releases goes live (shell string, or exec-form argv joined by spaces). Omitted when it declares none.
   */
  release_command?: string;
  /**
   * Where release_command is declared: a Compose service the workload waits for with service_completed_successfully, a Procfile release: process, or gregale.yaml release.command.
   */
  release_command_source?: string;
  /**
   * Effective policy selected by Compose `x-gregale-service-policy` (`project`, `declared` or `account`). New project workloads default to `project`; existing workloads retain their persisted policy when the extension is omitted.
   */
  service_binding_policy?: ServiceBindingPolicy;
  /**
   * Dependency-specific policy selected by Compose `x-gregale-service-reliability`.
   */
  service_reliability?: ServiceReliabilityPolicies;
  /**
   * Canonical URL transport selected by Compose `x-gregale-service-transport`. Omitted preserves the established transport; new workloads default to `http`.
   */
  service_binding_transport?: ServiceBindingTransport;
  /**
   * Effective policy selected by the Compose `x-gregale-preview-calls` extension. Defaults to `allow`.
   */
  preview_service_calls_policy?: PreviewServiceCallsPolicy;
  /**
   * Protocol from Compose `x-gregale-app-protocol` (`http1`, `http2` or `grpc`). Omitted when the file sets none.
   */
  app_protocol?: string;
  /**
   * Compose `x-gregale-streaming`. Omitted when the file sets none.
   */
  streaming?: boolean;
  /**
   * Compose `x-gregale-wake-ahead`. Omitted when the file sets none.
   */
  wake_ahead?: boolean;
  /**
   * Target-side service allowlist from Compose `x-gregale-allow-callers`. Omitted permits same-account callers; an empty array denies all.
   */
  allowed_service_callers?: Array<string>;
  /**
   * Target-side method/path grants from Compose `x-gregale-allow-call-scopes`. When present, callers missing from the map are denied.
   */
  allowed_service_call_scopes?: ServiceCallerScopes;
  class?: 'http' | 'graphql' | 'grpc' | 'job' | 'worker' | 'server' | 'unknown';
  /**
   * cron expression when declared (CronJob, render, serverless)
   */
  schedule?: string;
  ports: Array<number>;
  /**
   * KEYS only — never values; forbids logging secrets
   */
  env_keys?: Array<string>;
  /**
   * Explicit names from .gregale/required-secrets.json. Detected env_keys alone do not establish requirements.
   */
  required_env_keys?: Array<string>;
  /**
   * Names from env_keys and required_env_keys that will have no value in the selected environment: not configured on the app and not provided by the platform. Names only, never values.
   */
  unset_env_keys?: Array<string>;
  /**
   * For an unset_env_keys name with a Compose value, why that value is not imported. Never values.
   */
  unset_env_key_reasons?: Record<string, 'not_opted_in' | 'secret' | 'service_address' | 'local_address' | 'interpolated' | 'host_value' | 'empty' | 'invalid'>;
  /**
   * String literals in the workload's source that dial another service by its Compose name, which does not resolve on Gregale. At most a few per workload.
   */
  source_hosts?: Array<PlanSourceHost>;
  /**
   * Compose environment names whose plain values apply will write, because the project sets x-gregale-env-import: true and they are unset. Names only.
   */
  imported_env_keys?: Array<string>;
  /**
   * detector provenance, e.g. compose.yaml: api
   */
  source?: string;
  tier?: 'single' | 'convention' | 'workspace' | 'compose' | 'unknown';
  /**
   * Blast-radius projection. create = workload is new to the account; update = existing app matches (root_dir, name).
   */
  action?: 'create' | 'update';
  /**
   * App row ID the update targets. Empty iff action == create.
   */
  existing_app_id?: string;
  detected_by?: PlanDetectedBy;
};

