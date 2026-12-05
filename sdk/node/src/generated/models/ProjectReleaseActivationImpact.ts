/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseImpactWorkload } from './ProjectReleaseImpactWorkload.js';
/**
 * Observed review findings for the selected comparison and coverage of the underlying workload evidence.
 */
export type ProjectReleaseActivationImpact = {
  /**
   * Overall coverage of the reported checks, including project membership evidence.
   */
  coverage: 'complete' | 'partial' | 'unavailable';
  /**
   * Total confirmed breaking API changes, PostgreSQL switches, and failed or timed-out target release tasks.
   */
  finding_count: number;
  workloads: Array<ProjectReleaseImpactWorkload>;
};

