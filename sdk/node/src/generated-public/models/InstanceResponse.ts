/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppInstanceResources } from './AppInstanceResources.js';
/**
 * Read-only instance view: id, deployment, state (waking/running/...), lease uid, and host-side internal endpoint (loopback only).
 */
export type InstanceResponse = {
  id: string;
  app_id: string;
  deployment_id: string;
  state: string;
  host_ip?: string | null;
  ram_mb: number;
  resources?: AppInstanceResources;
  /**
   * True when this instance currently holds host memory. Historical parked, stopped, and failed rows report false.
   */
  resident: boolean;
  wake_id?: string;
  started_at?: string | null;
  last_request_at?: string | null;
  parked_at?: string | null;
  min_instances_target?: number | null;
  /**
   * Closed-set execution mode for this instance.
   */
  execution_mode?: 'normal' | 'mirror' | 'worker' | 'service' | 'job';
  /**
   * Reason for the most recent terminal transition. null when still running.
   */
  lifecycle_failure_reason?: 'startup_fail' | 'readiness_fail' | 'liveness_fail' | 'crash_loop' | 'oom' | 'clean_exit' | 'error_exit';
};

