/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { OperatorMultipartRecoveryItem } from './OperatorMultipartRecoveryItem.js';
/**
 * One page of the multipart recovery queue for a storage backend.
 */
export type OperatorMultipartRecoveryResponse = {
  backend_id: string;
  items: Array<OperatorMultipartRecoveryItem>;
  next_offset?: number;
  /**
   * Time at which a worker can next claim the throttled backend's recovery slot.
   */
  cooldown_until?: string;
  /**
   * Reason for the backend recovery cooldown.
   */
  cooldown_reason?: 'provider_throttled';
};

