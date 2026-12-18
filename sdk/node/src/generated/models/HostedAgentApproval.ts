/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A tool request awaiting or holding a decision.
 */
export type HostedAgentApproval = {
  id: string;
  run_id: string;
  tool: string;
  arguments_sha256: string;
  /**
   * Untrusted text supplied by the agent.
   */
  arguments_summary: string;
  state: 'pending' | 'approved' | 'denied' | 'expired' | 'closed';
  note?: string;
  created_at: string;
  expires_at: string;
  decided_at?: string;
};

