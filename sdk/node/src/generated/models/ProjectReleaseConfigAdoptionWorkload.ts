/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseConfigAdoptionVersion } from './ProjectReleaseConfigAdoptionVersion.js';
/**
 * Running instance counts grouped by their observed configuration versions for one deployment.
 */
export type ProjectReleaseConfigAdoptionWorkload = {
  app_id: string;
  app_slug: string;
  deployment_id: string;
  running: number;
  /**
   * Running instances confirmed on the latest published version.
   */
  current?: number;
  /**
   * Running instances confirmed on an older published version.
   */
  behind?: number;
  /**
   * Running instances without evidence for their current wake and environment.
   */
  unknown: number;
  versions: Array<ProjectReleaseConfigAdoptionVersion>;
};

