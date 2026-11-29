/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A current data object and the expected effect of its matching expiration rule.
 */
export type ObjectLifecyclePreviewMatch = {
  key: string;
  rule_id: string;
  /**
   * Effect of current expiration under the observed versioning state. A null delete marker replaces any existing null version.
   */
  action: 'permanently_delete' | 'create_delete_marker' | 'create_null_delete_marker' | 'retain_noncurrent' | 'remove_current';
};

