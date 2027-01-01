/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Supply text fixtures or select logged calls by app and optional feature. Omit quote to preview.
 */
export type AIComparisonRequest = {
  target: number;
  model?: string;
  judge_integration_id: string;
  judge_model: string;
  app_id?: string;
  /**
   * Exact model returned by the provider in the baseline log.
   */
  capture_model?: string;
  feature?: string;
  capture_ids?: Array<string>;
  fixtures?: Array<string>;
  budget_millicents: number;
  max_loss_rate: number;
  require_json?: boolean;
  expected?: Record<string, any>;
  quote?: string;
};

