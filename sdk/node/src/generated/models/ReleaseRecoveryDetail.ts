/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecovery } from './ReleaseRecovery.js';
import type { ReleaseRecoveryProgress } from './ReleaseRecoveryProgress.js';
import type { ReleaseRecoveryValidationHistoryEntry } from './ReleaseRecoveryValidationHistoryEntry.js';
import type { ReleaseRecoveryValidationSchedule } from './ReleaseRecoveryValidationSchedule.js';
import type { ReleaseRecoveryValidationSetup } from './ReleaseRecoveryValidationSetup.js';
import type { ReleaseRetentionCapture } from './ReleaseRetentionCapture.js';
/**
 * Release recovery detail.
 */
export type ReleaseRecoveryDetail = (ReleaseRecovery & {
  progress?: ReleaseRecoveryProgress;
  validation_schedule?: ReleaseRecoveryValidationSchedule;
  validation_setup?: ReleaseRecoveryValidationSetup;
  /**
   * Completed comparisons for earlier fixes, newest first by save time.
   */
  validation_history?: Array<ReleaseRecoveryValidationHistoryEntry>;
  /**
   * Capture status for scheduled retention comparisons on the current fix and previous fixes.
   */
  retention_captures?: Array<ReleaseRetentionCapture>;
});

