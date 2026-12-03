/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ReleaseEventRoutingRetryBatchHandlerRequest = {
  /**
   * One-based position of the item in the batch.
   */
  position: number;
  /**
   * Exact acceptance timestamp from the batch result.
   */
  expected_accepted_at: string;
  expected_routing_generation: string;
  expected_invocation_id: string;
  expected_invocation_created_at: string;
  expected_replay_generation: string;
};

