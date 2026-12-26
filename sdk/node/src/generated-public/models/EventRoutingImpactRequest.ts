/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventSubscriptionSpec } from './EventSubscriptionSpec.js';
/**
 * A retention window and proposed subscription set for a routing comparison.
 */
export type EventRoutingImpactRequest = {
  /**
   * Inclusive platform acceptance time.
   */
  from: string;
  /**
   * Exclusive platform acceptance time.
   */
  until: string;
  /**
   * Maximum retained envelopes examined.
   */
  limit?: number;
  /**
   * Proposed production subscription set. An empty array compares against removing every active subscription.
   */
  event_subscriptions: Array<EventSubscriptionSpec>;
};

