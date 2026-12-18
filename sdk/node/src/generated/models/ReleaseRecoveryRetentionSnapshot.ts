/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseRecoveryRetentionEvidence } from './ReleaseRecoveryRetentionEvidence.js';
import type { ReleaseRetentionAssessment } from './ReleaseRetentionAssessment.js';
import type { ReleaseRetentionTarget } from './ReleaseRetentionTarget.js';
export type ReleaseRecoveryRetentionSnapshot = (ReleaseRecoveryRetentionEvidence & {
  captured_at: string;
  target?: ReleaseRetentionTarget;
  assessment?: ReleaseRetentionAssessment;
});

