/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseImpactEvidence } from './ProjectReleaseImpactEvidence.js';
import type { ProjectReleaseWorkloadConfigDiff } from './ProjectReleaseWorkloadConfigDiff.js';
/**
 * Net changes to saved plain workload overrides for the captured graph.
 */
export type ProjectReleaseWorkloadConfigSummary = {
  coverage: ProjectReleaseImpactEvidence;
  workloads: Array<ProjectReleaseWorkloadConfigDiff>;
};

