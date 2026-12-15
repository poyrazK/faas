/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One sealed key with a rotation policy; the target fields are those of SecretRotationTarget. Never a value.
 */
export type SecretRotationItem = {
  kind: 'app' | 'group' | 'project_environment';
  app?: string;
  scope?: string;
  group?: string;
  project?: string;
  environment?: string;
  default?: boolean;
  key?: string;
  value_changed_at: string;
  every_days: number;
  /**
   * Whether the key's own policy or the owner default covers it.
   */
  policy_source: 'key' | 'default';
  due_at: string;
  status: 'ok' | 'due_soon' | 'overdue';
  /**
   * Whole days past due; absent unless overdue.
   */
  overdue_days?: number;
};

