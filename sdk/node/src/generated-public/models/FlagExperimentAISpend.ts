/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * AI gateway use by the variant's customers after first exposure, from the project's apps; cost in USD millicents.
 */
export type FlagExperimentAISpend = {
  customers_with_ai: number;
  requests: number;
  tokens: number;
  cost_millicents: number;
  /**
   * Cost per exposed customer
   */
  mean_cost_millicents: number;
  /**
   * Relative change of the mean against control (0.42 = 42% more); absent on control and while control's mean is 0.
   */
  change_vs_control?: number;
};

