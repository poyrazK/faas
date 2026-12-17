/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DatabaseSwitchHealthPolicy } from './DatabaseSwitchHealthPolicy.js';
import type { DatabaseSwitchVerificationRun } from './DatabaseSwitchVerificationRun.js';
/**
 * The captured verification policy, current attempt, and bounded history of prior attempts.
 */
export type DatabaseSwitchVerification = {
  policy: DatabaseSwitchHealthPolicy;
  current?: DatabaseSwitchVerificationRun;
  /**
   * Original failed verification and up to four prior rechecks, oldest first.
   */
  history?: Array<DatabaseSwitchVerificationRun>;
};

