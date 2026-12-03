/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseEnvironmentConfigChange } from './ProjectReleaseEnvironmentConfigChange.js';
export type ProjectReleaseConfigPublication = {
  version: number;
  published_at: string;
  coverage: 'complete' | 'unavailable';
  changes: Array<ProjectReleaseEnvironmentConfigChange>;
};

