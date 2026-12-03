/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The exact batch item that linked the replay to the original subscriber invocation.
 */
export type ReleaseEventRoutingRetryHandlerFinishedItem = {
  /**
   * One-based position of the replayed handler's item in the original routing batch.
   */
  position: number;
  job_id: string;
  acceptance_id: string;
  accepted_at: string;
  routing_generation: string;
};

