/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One retained earlier value of a group key. Metadata only; the value is never returned.
 */
export type SecretGroupValueVersion = {
  version: number;
  kid: string;
  /**
   * Per-owner HMAC fingerprint of this earlier value.
   */
  value_hash: string;
  /**
   * set: a new value replaced it; delete: the key was unset.
   */
  replaced_by: 'set' | 'delete';
  replaced_at: string;
};

