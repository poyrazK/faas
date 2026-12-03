/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
export type ReleaseEventRoutingImpactFinding = {
  kind: 'missed_subscriber' | 'extra_subscriber' | 'unverified';
  receipt: ReleaseEventRecoveryReceipt;
};

