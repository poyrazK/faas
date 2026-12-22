/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Metadata of one key of a secret group. The value is write-only.
 */
export type SecretGroupValue = {
  value_changed_at?: string;
  key: string;
  /**
   * Increases on every change of this group key.
   */
  version: number;
  /**
   * Recipient of the fleet key that sealed this group value.
   */
  kid: string;
  /**
   * Per-owner HMAC fingerprint of this group value.
   */
  value_hash: string;
  created_at: string;
  updated_at: string;
  /**
   * Source of the secret sync that owns this group key, such as doppler:shop/prd or op://Production/stripe. Absent for a group key set by hand; a synced key can only be changed at the provider or after it is detached.
   */
  synced_by?: string;
};

