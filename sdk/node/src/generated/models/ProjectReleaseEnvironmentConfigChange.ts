/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A key-level change between two published environment configurations.
 */
export type ProjectReleaseEnvironmentConfigChange = {
  /**
   * Plain environment variable name.
   */
  key: string;
  kind: 'added' | 'removed' | 'changed';
};

