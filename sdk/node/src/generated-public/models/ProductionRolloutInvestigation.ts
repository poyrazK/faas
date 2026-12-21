/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RolloutInvestigationPassing } from './RolloutInvestigationPassing.js';
import type { RolloutInvestigationTelemetry } from './RolloutInvestigationTelemetry.js';
/**
 * One durable read-only investigation for an exact HTTP 5xx rollout attempt.
 */
export type ProductionRolloutInvestigation = {
  id: string;
  status: 'pending' | 'complete' | 'partial';
  enqueued_at: string;
  completed_at?: string;
  last_passing?: RolloutInvestigationPassing;
  telemetry?: RolloutInvestigationTelemetry;
};

