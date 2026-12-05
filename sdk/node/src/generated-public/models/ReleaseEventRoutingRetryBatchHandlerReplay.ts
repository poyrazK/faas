/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { EventRecoveryExecution } from './EventRecoveryExecution.js';
/**
 * A subscriber invocation identifier and its observed execution outcome.
 */
export type ReleaseEventRoutingRetryBatchHandlerReplay = {
  invocation_id: string;
  execution: EventRecoveryExecution;
};

