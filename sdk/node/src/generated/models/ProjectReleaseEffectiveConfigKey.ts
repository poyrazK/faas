/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One effective variable key change with its configuration origin on each side.
 */
export type ProjectReleaseEffectiveConfigKey = {
  key: string;
  kind: 'added' | 'removed' | 'changed' | 'source_changed' | 'masked' | 'unknown';
  from_origin?: 'app' | 'project_environment';
  to_origin?: 'app' | 'project_environment';
};

