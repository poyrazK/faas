/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecution } from './EventRecoveryExecution.js';
/**
 * Current routing and handler evidence for the backfill item that recovered the watched acceptance.
 */
export type ReleaseEventRoutingReceiptRecovery = {
  job_id: string;
  /**
   * Metadata endpoint filtered to the exact backfill item.
   */
  item_url: string;
  /**
   * Current routing state of the backfill item.
   */
  routing_state: string;
  routing_attempts: number;
  failure_code?: string;
  execution?: EventRecoveryExecution;
  /**
   * Link to the exact retained handler invocation when the caller has access.
   */
  invocation_url?: string;
};

