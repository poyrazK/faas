/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectEnvironmentConfigChange } from './ProjectEnvironmentConfigChange.js';
/**
 * One stored configuration version and the keys it changed from the version before it.
 */
export type ProjectEnvironmentConfigVersion = {
  version: number;
  config_hash: string;
  created_at: string;
  changes: Array<ProjectEnvironmentConfigChange>;
};

