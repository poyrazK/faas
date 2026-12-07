/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventLossCanaryHold } from './EventLossCanaryHold.js';
import type { EventLossGate } from './EventLossGate.js';
import type { EventRoutingImpactResponse } from './EventRoutingImpactResponse.js';
/**
 * Retained-event evidence and the gate decision for a production promotion.
 */
export type EventLossPromotionReport = {
  deployment_id: string;
  /**
   * Fingerprint of the active matching configuration.
   */
  active_sha256: string;
  /**
   * Fingerprint of the stored release subscription declaration.
   */
  proposed_sha256: string;
  gate: EventLossGate;
  history: EventRoutingImpactResponse;
  /**
   * For cumulative canaries, the minimum number of events to examine. The history covers the canary so far and is truncated while receipts are waiting to be checked.
   */
  min_events?: number;
  hold?: EventLossCanaryHold;
};

