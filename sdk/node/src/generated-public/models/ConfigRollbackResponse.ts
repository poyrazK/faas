/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConfigChangeReceipt } from './ConfigChangeReceipt.js';
import type { ConfigSecretDifference } from './ConfigSecretDifference.js';
/**
 * What a config rollback changed: variables set and deleted, secrets restored from their retained sealed versions (kept up to 30 days), and the secrets it could not restore.
 */
export type ConfigRollbackResponse = {
  restored_revision: number;
  change?: ConfigChangeReceipt;
  set: Array<string>;
  deleted: Array<string>;
  secrets_not_restored: Array<ConfigSecretDifference>;
  secrets_restored: Array<string>;
  /**
   * Sealed values removed because the revision held the key as a plain variable (one kind per key).
   */
  secrets_removed?: Array<string>;
};

