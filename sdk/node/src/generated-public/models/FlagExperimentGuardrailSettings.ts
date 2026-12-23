/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FlagExperimentGuardrailSetting } from './FlagExperimentGuardrailSetting.js';
/**
 * An experiment's guardrails.
 */
export type FlagExperimentGuardrailSettings = {
  server_error_rate: FlagExperimentGuardrailSetting;
  p95_latency: FlagExperimentGuardrailSetting;
  /**
   * Present only when the AI cost guardrail is on; max_increase is relative.
   */
  ai_cost?: FlagExperimentGuardrailSetting;
};

