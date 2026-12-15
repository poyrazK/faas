/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseEnvironmentConfigChange } from './ProjectReleaseEnvironmentConfigChange.js';
import type { ProjectReleaseImpactEvidence } from './ProjectReleaseImpactEvidence.js';
/**
 * Changes to plain workload variable keys. Values and secret metadata are omitted.
 */
export type ProjectReleaseWorkloadConfigDiff = {
  app_id: string;
  app_slug: string;
  /**
   * Configuration scope of the captured deployment.
   */
  scope?: string;
  coverage: ProjectReleaseImpactEvidence;
  from_revision?: number;
  to_revision?: number;
  /**
   * Total changed keys including keys omitted from changes.
   */
  change_count: number;
  changes: Array<ProjectReleaseEnvironmentConfigChange>;
};

