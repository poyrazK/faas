/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A current delete marker evaluated for expiration using observed version history.
 */
export type ObjectLifecycleDeleteMarkerPreview = {
  key: string;
  last_modified: string;
  /**
   * Rule matching the marker age and key prefix.
   */
  rule_id?: string;
  status: 'eligible' | 'older_versions_remain' | 'unverified';
  reason?: 'history_unavailable' | 'protection_unavailable' | 'deletion_unavailable';
};

