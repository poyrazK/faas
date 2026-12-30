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
  /**
   * True when the call sends more than arguments_summary shows. Absent otherwise.
   */
  arguments_incomplete?: boolean;
  /**
   * What holds the call: the tool's mode (policy), outside content (taint), a rule or a limit.
   */
  reason?: 'policy' | 'taint' | 'rule' | 'limit';
  /**
   * What the rule or limit says. Also names a limit the call passes while it waits for another reason.
   */
  detail?: string;
  state: 'pending' | 'approved' | 'denied' | 'expired' | 'closed';
  note?: string;
  created_at: string;
  expires_at: string;
  decided_at?: string;
};

