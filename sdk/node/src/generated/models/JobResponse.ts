/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FailureRules } from './FailureRules.js';
import type { JobPrefixInput } from './JobPrefixInput.js';
import type { SchedulePolicy } from './SchedulePolicy.js';
/**
 * Wire projection of state.Job.
 */
export type JobResponse = {
  id: string;
  account_id: string;
  name: string;
  kind: 'batch' | 'recurring' | 'image_run';
  /**
   * Recurring five-field cron expression, when configured.
   */
  schedule?: string;
  /**
   * IANA timezone used to evaluate the recurring schedule.
   */
  timezone?: string;
  input_prefix?: JobPrefixInput;
  /**
   * Most recent scheduled occurrence that created a run.
   */
  last_scheduled_at?: string;
  schedule_policy?: SchedulePolicy;
  failure_rules?: FailureRules;
  image_ref: string;
  /**
   * Immutable OCI manifest digest selected from image_ref.
   */
  image_resolved_digest?: string;
  /**
   * Canonical ext4 artifact key consumed by the VM manager.
   */
  image_storage_key?: string;
  image_materialization_status: 'pending' | 'verifying_legacy' | 'ready' | 'failed';
  /**
   * Actionable pull/build failure when materialization_status is failed.
   */
  image_materialization_error?: string;
  image_materialized_at?: string;
  command: Array<string>;
  env_overrides?: Record<string, string>;
  ram_mb: number;
  task_timeout_sec: number;
  max_parallelism: number;
  retry_max: number;
  status: 'active' | 'paused' | 'deleted';
  created_at: string;
  updated_at: string;
};

