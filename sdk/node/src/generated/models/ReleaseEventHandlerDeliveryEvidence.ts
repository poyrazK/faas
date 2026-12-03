/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ReleaseEventHandlerDeliveryEvidence = {
  stage: 'publish' | 'routing' | 'execution';
  status: 'pending' | 'running' | 'awaiting_acknowledgment' | 'passed' | 'failed' | 'timed_out';
  invocation_id?: string;
  subscription_sha256?: string;
  attempts: number;
  acknowledged: boolean;
  code?: string;
};

