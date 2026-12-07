/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentHealthcheck } from './DeploymentHealthcheck.js';
import type { PlanWorkload } from './PlanWorkload.js';
import type { WorkloadPort } from './WorkloadPort.js';
/**
 * Planned workload and provided key names used by metadata-only deployment readiness checks.
 */
export type ProjectDeploymentCheckWorkload = {
  workload: PlanWorkload;
  readiness_check?: DeploymentHealthcheck;
  internal_ports?: Array<WorkloadPort>;
  /**
   * Whether a Gregale manifest exists in the selected source. Omitted means this was not checked.
   */
  source_manifest_present?: boolean;
  command_shell?: boolean;
  release_command?: Array<string>;
  release_command_shell?: boolean;
  /**
   * Key names proposed by a separate secrets input; values are never included.
   */
  provided_keys?: Array<string>;
};

