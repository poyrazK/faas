/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A noncurrent data version evaluated for expiration and observed protection.
 */
export type ObjectLifecycleVersionPreview = {
  key: string;
  last_modified: string;
  size_bytes: number;
  /**
   * A confirmed matching rule ID when eligibility can be evaluated.
   */
  rule_id?: string;
  /**
   * Noncurrent age basis from validated version history.
   */
  noncurrent_since?: string;
  status: 'eligible' | 'protected' | 'unverified';
  reason?: 'legal_hold' | 'event_hold' | 'retention' | 'history_unavailable' | 'metadata_unavailable' | 'protection_unavailable' | 'deletion_unavailable';
  /**
   * Observed deadline for active fixed retention.
   */
  retain_until?: string;
};

