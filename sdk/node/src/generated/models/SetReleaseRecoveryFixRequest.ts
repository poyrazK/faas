/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryValidationTarget } from './ReleaseRecoveryValidationTarget.js';
/**
 * Set release recovery fix request.
 */
export type SetReleaseRecoveryFixRequest = {
  /**
   * Activation after the reviewed release in the same environment.
   */
  activation_id: string;
  /**
   * Full entry days per period. Omit to preserve the selection or use one day for a new fix.
   */
  validation_window_days?: 1 | 3 | 7;
  /**
   * Success target for this activation. Omit to preserve it or use null to remove it before validation is saved.
   */
  validation_target?: (ReleaseRecoveryValidationTarget | null);
};

