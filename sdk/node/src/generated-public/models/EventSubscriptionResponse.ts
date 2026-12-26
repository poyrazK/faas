/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRoutingRetryPolicy } from './EventRoutingRetryPolicy.js';
/**
 * One manifest-declared event subscription reconciled for an app.
 */
export type EventSubscriptionResponse = {
  /**
   * Schema versions this subscription currently accepts. An empty list accepts any version.
   */
  schema_versions?: Array<string>;
  routing_retry_policy?: EventRoutingRetryPolicy;
  id: string;
  app_id: string;
  /**
   * Configured CloudEvents source pattern for the subscription, with wildcards when present.
   */
  source: string;
  /**
   * Configured CloudEvents type pattern for the subscription, with wildcards when present.
   */
  type: string;
  /**
   * Normalized JSON predicate stored for this subscription.
   */
  filter: Record<string, any>;
  /**
   * Name of the app work policy linked to this subscription.
   */
  work_policy?: string;
  /**
   * Envelope selector the subscription uses to identify keyed work.
   */
  work_key?: string;
  /**
   * Envelope selector used for fairness groups. The work key is used by default.
   */
  work_fairness_key?: string;
  /**
   * Whether a matching event enqueues an invocation or cancels pending work.
   */
  work_action?: 'invoke' | 'cancel_pending';
  /**
   * Whether deliveries for the same work key wait for earlier matching events.
   */
  ordered?: boolean;
  enabled: boolean;
  /**
   * Project environment slug whose events the subscription receives; omitted is production.
   */
  environment?: string;
  created_at: string;
  updated_at: string;
};

