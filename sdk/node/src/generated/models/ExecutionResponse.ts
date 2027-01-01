/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ExecutionArtifact } from './ExecutionArtifact.js';
import type { ExecutionFailure } from './ExecutionFailure.js';
import type { ExecutionNetworkPolicy } from './ExecutionNetworkPolicy.js';
import type { ExecutionResultValidation } from './ExecutionResultValidation.js';
import type { ExecutionTaskRef } from './ExecutionTaskRef.js';
import type { ExecutionUsage } from './ExecutionUsage.js';
import type { ResolvedExecutionLimits } from './ResolvedExecutionLimits.js';
import type { RunAttribution } from './RunAttribution.js';
/**
 * Disposable execution receipt. Runs-only keys can read only receipts
 * created by their key family; broad credentials retain account-wide
 * access. Source and input are intentionally omitted. A terminal response is written only after the
 * execution VM has been destroyed. Optional workflow metadata is echoed
 * as a grouping aid and remains subject to the same ownership boundary.
 *
 */
export type ExecutionResponse = {
  attribution?: RunAttribution;
  task?: ExecutionTaskRef;
  /**
   * Dependency environment used for this Run, when the request selected one.
   */
  environment_id?: string;
  result_validation?: ExecutionResultValidation;
  profile?: 'standard' | 'python-data-v1';
  /**
   * Scheduler-pinned base image digest, recorded before dispatch of a dependency profile.
   */
  runtime_image_digest?: string;
  /**
   * Immutable versions declared by the selected profile and verified by its guest before caller code runs.
   */
  packages?: Record<string, string>;
  id: string;
  /**
   * Caller-generated workflow grouping id, when assigned.
   */
  workflow_id?: string;
  /**
   * Optional step label, when assigned.
   */
  step_label?: string;
  status: 'queued' | 'restoring' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'out_of_memory' | 'cancelled';
  runtime: 'node22' | 'node24' | 'python312' | 'python313';
  network?: ExecutionNetworkPolicy;
  limits: ResolvedExecutionLimits;
  /**
   * Selected output files, present only after successful execution and VM teardown.
   */
  artifacts?: Array<ExecutionArtifact>;
  /**
   * Terminal JSON result, omitted when unavailable.
   */
  result?: any;
  stdout?: string;
  stderr?: string;
  output_truncated: boolean;
  exit_code?: number | null;
  usage?: (ExecutionUsage | null);
  failure?: (ExecutionFailure | null);
  created_at: string;
  started_at?: string | null;
  /**
   * How the Run's VM started: `template` restored a VM captured for the Run's runtime, memory and ephemeral disk, `cold_boot` booted a new one. Both run the same program in the same isolation; a template only starts sooner. Absent until the Run is running, and on Runs that never started.
   */
  start_path?: 'template' | 'cold_boot';
  finished_at?: string | null;
  /**
   * When the result, stdout, stderr and inline artifacts were cleared at the end of the plan's output window. Status, failure and usage remain.
   */
  output_expired_at?: string | null;
};

