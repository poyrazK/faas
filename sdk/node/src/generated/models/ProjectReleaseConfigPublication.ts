/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseEnvironmentConfigChange } from './ProjectReleaseEnvironmentConfigChange.js';
/**
 * A configuration publication event with its recorded key changes and evidence coverage.
 */
export type ProjectReleaseConfigPublication = {
  version: number;
  published_at: string;
  coverage: 'complete' | 'unavailable';
  changes: Array<ProjectReleaseEnvironmentConfigChange>;
};

