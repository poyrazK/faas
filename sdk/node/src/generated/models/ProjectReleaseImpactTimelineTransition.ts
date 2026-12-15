/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
import type { ProjectReleaseActivationChange } from './ProjectReleaseActivationChange.js';
import type { ProjectReleaseActivationImpact } from './ProjectReleaseActivationImpact.js';
import type { ProjectReleaseActivationRestoredWorkload } from './ProjectReleaseActivationRestoredWorkload.js';
/**
 * Changes from the graph immediately before this activation to the graph after it.
 */
export type ProjectReleaseImpactTimelineTransition = {
  activation: ProjectReleaseActivation;
  /**
   * Availability of the membership evidence for this transition.
   */
  membership: 'complete' | 'partial' | 'unavailable';
  workloads: Array<ProjectReleaseActivationChange>;
  /**
   * Workloads that returned to their deployment from the selected baseline at this activation.
   */
  restored_workloads?: Array<ProjectReleaseActivationRestoredWorkload>;
  impact: ProjectReleaseActivationImpact;
};

