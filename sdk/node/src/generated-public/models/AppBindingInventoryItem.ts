/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { BindingApplicationAdoption } from './BindingApplicationAdoption.js';
import type { BindingRefresh } from './BindingRefresh.js';
import type { BindingVerification } from './BindingVerification.js';
import type { OutboundBindingProbePolicy } from './OutboundBindingProbePolicy.js';
import type { QueueBindingCanary } from './QueueBindingCanary.js';
import type { ServiceBindingInventoryContext } from './ServiceBindingInventoryContext.js';
/**
 * Public binding configuration with separately reported runtime observations and verification status.
 */
export type AppBindingInventoryItem = {
  service_context?: ServiceBindingInventoryContext;
  /**
   * Exact service recipient selected explicitly or resolved from the managed reviewed release.
   */
  service_target_deployment_id?: string;
  queue_canary?: QueueBindingCanary;
  /**
   * Whether the exact selected deployment and current consumer can admit a canary.
   */
  queue_canary_supported?: boolean;
  /**
   * Sanitized reason canary publication is unavailable.
   */
  queue_canary_reason?: string;
  /**
   * Explicit queue environment; empty means shared legacy binding. Distinguishes app-wide scope from an environment named app. Consumer-readiness policies require this field; older inventories omit it.
   */
  queue_environment?: string;
  type: 'service' | 'postgres' | 'object_storage' | 'queue' | 'outbound';
  name: string;
  /**
   * Logical binding name or environment key. Empty for outbound bindings.
   */
  binding: string;
  /**
   * Resource environment scope or app for an app-wide binding.
   */
  scope: string;
  access: string;
  /**
   * Configuration or provisioning state; never evidence of connectivity.
   */
  state: string;
  /**
   * Last-known queue consumer liveness (healthy, stale or degraded), otherwise unknown.
   */
  runtime_status: string;
  /**
   * Latest platform canary: passed, failed, unknown or stale. Managed edges without a known verification contract remain unsupported. Deployment or configuration changes invalidate old evidence. Inventory does not run probes.
   */
  verification_status: string;
  verification?: BindingVerification;
  restored_object_verification?: BindingVerification;
  refresh?: BindingRefresh;
  application_adoption?: BindingApplicationAdoption;
  /**
   * Scheduler observation time. Absent when no observation exists.
   */
  observed_at?: string;
  http_url?: string;
  https_env?: string;
  https_url?: string;
  transport?: string;
  credential_generation?: number;
  rotation_pending?: boolean;
  /**
   * An object storage binding without a stored key: the app gets credentials from its credentials URL (preview).
   */
  keyless?: boolean;
  consumer_state?: string;
  consumer_state_reason?: string;
  consumer_liveness?: string;
  outbound_probe?: OutboundBindingProbePolicy;
  credential_configured?: boolean;
  allowed_methods?: Array<string>;
  allowed_path_prefixes?: Array<string>;
};

