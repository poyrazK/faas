/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseGatewayPolicyWorkload } from './ProjectReleaseGatewayPolicyWorkload.js';
/**
 * Gateway policy comparison for authorized workloads in the captured activation.
 */
export type ProjectReleaseGatewayPolicyDiff = {
  coverage: 'complete' | 'partial' | 'unavailable';
  /**
   * Workloads with policy changes or incomplete comparison evidence.
   */
  workloads: Array<ProjectReleaseGatewayPolicyWorkload>;
};

