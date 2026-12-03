/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseEventHandlerDeliveryEvidence } from './ReleaseEventHandlerDeliveryEvidence.js';
import type { ReleaseEventHandlerEventEvidence } from './ReleaseEventHandlerEventEvidence.js';
/**
 * Execution and acknowledgement results for a declared handler-check fixture.
 */
export type ReleaseEventHandlerResult = {
  name: string;
  status: 'pending' | 'running' | 'awaiting_acknowledgment' | 'passed' | 'failed' | 'timed_out';
  attempts: number;
  acknowledged: boolean;
  code?: string;
  event_assertion?: ReleaseEventHandlerEventEvidence;
  delivery?: ReleaseEventHandlerDeliveryEvidence;
};

