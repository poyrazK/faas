/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectBucket } from './ObjectBucket.js';
/**
 * App bucket catalog and operator-configured preview capabilities.
 */
export type ObjectBucketList = {
  items: Array<ObjectBucket>;
  enabled: boolean;
  regions: Array<string>;
  default_region: string;
  max_upload_bytes: number;
  max_buckets_per_app: number;
  /**
   * Environment of a bucket created without one. It is production for an app in a production release.
   */
  default_scope?: string;
  /**
   * Largest single PUT accepted by the configured upload profile.
   */
  max_single_put_bytes?: number;
  /**
   * Largest multipart part accepted by the configured upload profile.
   */
  max_part_bytes?: number;
  /**
   * Combined request staging and forwarding deadline in seconds.
   */
  transfer_timeout_seconds?: number;
  /**
   * Configured body size contract for the branded storage origin.
   */
  upload_profile?: 'proxied' | 'direct';
};

