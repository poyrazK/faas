/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventRecoveryReceipt } from './ReleaseEventRecoveryReceipt.js';
/**
 * A categorized finding for an original event affected by a routing incident.
 */
export type ReleaseEventRoutingImpactFinding = {
  kind: 'missed_subscriber' | 'extra_subscriber' | 'unverified';
  receipt: ReleaseEventRecoveryReceipt;
};

