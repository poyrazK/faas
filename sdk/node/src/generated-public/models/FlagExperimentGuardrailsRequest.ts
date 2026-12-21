/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FlagExperimentGuardrailRequest } from './FlagExperimentGuardrailRequest.js';
/**
 * Changes the default guardrails; server error rate and p95 latency are on unless turned off, AI cost is off unless set.
 */
export type FlagExperimentGuardrailsRequest = {
  server_error_rate?: FlagExperimentGuardrailRequest;
  p95_latency?: FlagExperimentGuardrailRequest;
  /**
   * Turns the AI cost guardrail on (preview): max_increase is the largest relative increase of the mean AI cost per customer, 0.05 to 10 (0.2 = 20%).
   */
  ai_cost?: FlagExperimentGuardrailRequest;
};

