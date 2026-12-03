/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentConfigVersion } from './ProjectEnvironmentConfigVersion.js';
/**
 * An environment's configuration versions, newest first.
 */
export type ProjectEnvironmentConfigVersionsResponse = {
  project_slug: string;
  environment: string;
  versions: Array<ProjectEnvironmentConfigVersion>;
};

