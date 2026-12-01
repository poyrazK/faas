/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectVersionInventoryBreakdown } from './ObjectVersionInventoryBreakdown.js';
/**
 * Upload admission and inventory snapshot for a bucket and its billing scope.
 */
export type ObjectBucketUploadCapacity = {
  fresh: boolean;
  billing_scope: 'account' | 'organization';
  /**
   * Remaining bucket capacity after reservations. Omitted when accounting is stale.
   */
  bucket_available_bytes?: number;
  /**
   * Remaining account or organization capacity after reservations. Omitted when accounting is stale.
   */
  shared_available_bytes?: number;
  /**
   * Live multipart uploads in the selected bucket.
   */
  unfinished_uploads: number;
  /**
   * Bytes in the last completed bucket inventory. Omitted until an inventory is recorded.
   */
  inventory_bytes?: number;
  /**
   * When the last completed bucket inventory was recorded.
   */
  inventory_observed_at?: string;
  /**
   * Bytes counted toward the bucket limit by upload admission including reservations. Omitted when accounting is stale.
   */
  bucket_capacity_bytes?: number;
  /**
   * Bytes held in multipart part reservations in this bucket.
   */
  multipart_reserved_bytes?: number;
  /**
   * Total declared bytes of unfinished fixed-size multipart uploads. Upload admission accounts for these within write reservations.
   */
  fixed_multipart_upload_bytes?: number;
  version_inventory?: ObjectVersionInventoryBreakdown;
};

