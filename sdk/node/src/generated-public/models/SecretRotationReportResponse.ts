/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretRotationItem } from './SecretRotationItem.js';
/**
 * Keys with a rotation policy, most overdue first.
 */
export type SecretRotationReportResponse = {
  items: Array<SecretRotationItem>;
  /**
   * How many keys are overdue.
   */
  overdue: number;
  /**
   * How many keys are due within seven days.
   */
  due_soon: number;
  /**
   * Set when the owner has more app secrets than a report reads (20,000); keys past them are missing.
   */
  truncated?: boolean;
};

