/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Metadata of one secret shared by every service of a project environment. The value is write-only.
 */
export type ProjectEnvironmentSharedSecret = {
  value_changed_at?: string;
  key: string;
  /**
   * Increases on every value change.
   */
  version: number;
  /**
   * Recipient of the fleet key that sealed the value.
   */
  kid: string;
  /**
   * HMAC fingerprint of the value, for comparing values without revealing them.
   */
  value_hash: string;
  created_at: string;
  updated_at: string;
  /**
   * Source of the secret sync that owns this key, such as doppler:shop/prd or op://Production/stripe. Absent for a key set by hand; a synced key can only be changed at the provider or after it is detached.
   */
  synced_by?: string;
};

