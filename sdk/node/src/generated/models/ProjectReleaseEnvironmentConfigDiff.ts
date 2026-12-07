/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseConfigVersion } from './ProjectReleaseConfigVersion.js';
import type { ProjectReleaseEnvironmentConfigChange } from './ProjectReleaseEnvironmentConfigChange.js';
/**
 * Published environment configuration versions and the keys changed between them.
 */
export type ProjectReleaseEnvironmentConfigDiff = {
  coverage: 'complete' | 'unavailable';
  baseline?: ProjectReleaseConfigVersion;
  target?: ProjectReleaseConfigVersion;
  changes: Array<ProjectReleaseEnvironmentConfigChange>;
};

