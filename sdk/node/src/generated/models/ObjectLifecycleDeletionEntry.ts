/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectLifecycleProtectionDeferral } from './ObjectLifecycleProtectionDeferral.js';
/**
 * Recorded lifecycle attempt with a customer-facing key and rule identity.
 */
export type ObjectLifecycleDeletionEntry = {
  id: string;
  key: string;
  rule_id: string;
  rule_kind: 'current' | 'noncurrent' | 'expired_marker';
  /**
   * Gregale version selector for an exact target when available.
   */
  version_id?: string;
  outcome: 'pending' | 'deferred' | 'completed' | 'failed';
  /**
   * Recorded effect of a completed attempt.
   */
  effect?: 'permanent_delete' | 'create_delete_marker' | 'remove_expired_delete_marker' | 'remove_noncurrent_delete_marker' | 'expire_current_without_marker' | 'remove_version_unknown_type';
  /**
   * The receipt records exact-version absence proof.
   */
  verified: boolean;
  reason?: 'object_protected' | 'provider_uncertain' | 'configuration' | 'preparation_failed' | 'preparation_expired' | 'provider_rejected';
  updated_at: string;
  protection_deferral?: ObjectLifecycleProtectionDeferral;
};

