/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RetentionAlertAccount } from './RetentionAlertAccount.js';
/**
 * Retention alert accounts page.
 */
export type RetentionAlertAccountsPage = {
  /**
   * Inclusive start of the latest cohort's checkpoint window.
   */
  from: string;
  /**
   * Exclusive end of the checkpoint window.
   */
  until: string;
  /**
   * Number of accounts that missed the checkpoint when the alert fired.
   */
  missed: number;
  /**
   * Number of saved accounts still present in the project account directory.
   */
  total: number;
  accounts: Array<RetentionAlertAccount>;
  next_cursor?: string;
};

