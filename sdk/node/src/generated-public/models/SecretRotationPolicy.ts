/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One stored rotation policy, its target named by slug (see SecretRotationTarget).
 */
export type SecretRotationPolicy = {
  kind: 'default' | 'app' | 'group' | 'project_environment';
  app?: string;
  scope?: string;
  group?: string;
  project?: string;
  environment?: string;
  default?: boolean;
  key?: string;
  every_days: number;
  updated_at: string;
};

