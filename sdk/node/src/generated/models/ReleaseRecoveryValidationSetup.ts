/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryValidationOption } from './ReleaseRecoveryValidationOption.js';
import type { ReleaseRecoveryValidationTarget } from './ReleaseRecoveryValidationTarget.js';
/**
 * Release recovery validation setup.
 */
export type ReleaseRecoveryValidationSetup = {
  /**
   * Selected window for this activation or one day by default.
   */
  window_days: 1 | 3 | 7;
  /**
   * A saved comparison locks the window and target for this activation.
   */
  locked: boolean;
  target?: ReleaseRecoveryValidationTarget;
  options: Array<ReleaseRecoveryValidationOption>;
};

