/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseEffectiveConfigDiff } from './ProjectReleaseEffectiveConfigDiff.js';
import type { ProjectReleaseImpactEvidence } from './ProjectReleaseImpactEvidence.js';
/**
 * Net plain-input comparisons for authorized workloads in the captured graph.
 */
export type ProjectReleaseEffectiveConfigSummary = {
  coverage: ProjectReleaseImpactEvidence;
  workloads: Array<ProjectReleaseEffectiveConfigDiff>;
};

