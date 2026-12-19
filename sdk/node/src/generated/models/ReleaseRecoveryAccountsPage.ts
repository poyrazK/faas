/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryAccount } from './ReleaseRecoveryAccount.js';
/**
 * Release recovery accounts page.
 */
export type ReleaseRecoveryAccountsPage = {
  from: string;
  /**
   * Exclusive observation cutoff.
   */
  until: string;
  total: number;
  accounts: Array<ReleaseRecoveryAccount>;
  /**
   * Pass as after to read the next page.
   */
  next_cursor?: string;
};

