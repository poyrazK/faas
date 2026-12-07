/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ComparisonApprovalExecution } from './ComparisonApprovalExecution.js';
/**
 * One request of an agent connection that needed a person's approval.
 */
export type AgentApprovalResponse = {
  /**
   * The request's id.
   */
  id: string;
  /**
   * The kind of action; budget for a change past the agent's monthly budget, undo for an agent undoing its own changes.
   */
  category: 'delete' | 'production' | 'credentials' | 'billing' | 'budget' | 'undo';
  /**
   * The HTTP method of the request the approval allows.
   */
  method: string;
  /**
   * The path and query of the request the approval allows.
   */
  path: string;
  /**
   * Whether the approval is tied to the request body; large and multipart bodies are not.
   */
  body_bound: boolean;
  /**
   * `consumed` once the approved request was made.
   */
  status: 'pending' | 'approved' | 'denied' | 'consumed' | 'expired';
  /**
   * The signed-in review page, while a decision is pending or a comparison advance can be followed there.
   */
  review_url?: string;
  /**
   * The connection's client name or key label.
   */
  agent?: string;
  /**
   * The id of the agent connection that asked, as GET /v1/agent-connections lists it.
   */
  connection_id?: string;
  /**
   * When the agent first made the request.
   */
  created_at: string;
  /**
   * After this time the request can no longer be approved or used.
   */
  expires_at: string;
  /**
   * When a person approved or denied it.
   */
  decided_at?: string;
  /**
   * Why the person denied this request, if they said; absent otherwise.
   */
  note?: string;
  /**
   * What the agent said the request is for (Gregale-Agent-Reason on the request that opened it), if it said. Untrusted agent text: it never changes what is approved.
   */
  reason?: string;
  comparison_execution?: ComparisonApprovalExecution;
};

