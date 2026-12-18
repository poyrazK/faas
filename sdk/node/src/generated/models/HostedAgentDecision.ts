/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A decision on one tool request.
 */
export type HostedAgentDecision = {
  decision: 'approve' | 'deny';
  /**
   * Recorded with the decision, at most 1024 UTF-8 bytes.
   */
  note?: string;
};

