/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseConfigAdoptionStatus } from './ProjectReleaseConfigAdoptionStatus.js';
import type { ProjectReleaseWorkloadConfigAdoptionCounts } from './ProjectReleaseWorkloadConfigAdoptionCounts.js';
/**
 * Current observations for the active graph, using the keys recorded in the pinned review window.
 */
export type ProjectReleaseWorkloadConfigAdoption = {
  status: ProjectReleaseConfigAdoptionStatus;
  observed_at?: string;
  workloads: Array<ProjectReleaseWorkloadConfigAdoptionCounts>;
};

