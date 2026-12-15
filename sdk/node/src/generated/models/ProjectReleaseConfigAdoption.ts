/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseConfigAdoptionDiff } from './ProjectReleaseConfigAdoptionDiff.js';
import type { ProjectReleaseConfigAdoptionStatus } from './ProjectReleaseConfigAdoptionStatus.js';
import type { ProjectReleaseConfigAdoptionWorkload } from './ProjectReleaseConfigAdoptionWorkload.js';
/**
 * Plain configuration versions observed on currently running instances of the selected target graph.
 */
export type ProjectReleaseConfigAdoption = {
  status: ProjectReleaseConfigAdoptionStatus;
  observed_at?: string;
  /**
   * Latest published version at observation time. Version zero is the initial empty configuration.
   */
  latest_version?: number;
  workloads: Array<ProjectReleaseConfigAdoptionWorkload>;
  /**
   * One redacted diff to the latest version for each older version still observed.
   */
  version_diffs?: Array<ProjectReleaseConfigAdoptionDiff>;
};

