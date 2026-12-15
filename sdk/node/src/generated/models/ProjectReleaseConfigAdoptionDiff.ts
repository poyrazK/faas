/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseEnvironmentConfigChange } from './ProjectReleaseEnvironmentConfigChange.js';
/**
 * Redacted changes to inherited environment keys from an observed older version to the latest published version.
 */
export type ProjectReleaseConfigAdoptionDiff = {
  from_version: number;
  coverage: 'complete' | 'unavailable';
  changes: Array<ProjectReleaseEnvironmentConfigChange>;
};

