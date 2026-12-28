/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerStatementAgentTaskResponse } from './APIConsumerStatementAgentTaskResponse.js';
import type { APIConsumerStatementFeeResponse } from './APIConsumerStatementFeeResponse.js';
import type { APIConsumerUsageStatementBucketResponse } from './APIConsumerUsageStatementBucketResponse.js';
import type { APIConsumerUsageWaiverResponse } from './APIConsumerUsageWaiverResponse.js';
/**
 * Immutable, auditable API consumer usage snapshot. One period can hold several revisions: a changed draft is superseded by the next revision, and every revision after a finalized one carries only usage that arrived later.
 */
export type APIConsumerUsageStatementResponse = {
  id: string;
  consumer_id: string;
  period_start: string;
  period_end: string;
  revision: number;
  status: 'draft' | 'finalized' | 'superseded';
  currency?: string;
  billable_units: number;
  unpriced_units: number;
  amount_millicents: number;
  priced: boolean;
  waiver?: APIConsumerUsageWaiverResponse;
  buckets: Array<APIConsumerUsageStatementBucketResponse>;
  /**
   * The month's base fees and minimum top-ups; amount_millicents includes them.
   */
  fees?: Array<APIConsumerStatementFeeResponse>;
  /**
   * Completed paid handoffs from the consumer's agents to the app's agent card skills, at the card price in USD; amount_millicents includes them.
   */
  agent_tasks?: Array<APIConsumerStatementAgentTaskResponse>;
  as_of: string;
  created_at: string;
  finalized_at?: string | null;
  /**
   * Prepaid credit drawn when this usage statement was finalized.
   */
  credit_applied_millicents?: number;
  /**
   * amount_millicents less credit_applied_millicents: what is left to bill.
   */
  amount_due_millicents?: number;
};

