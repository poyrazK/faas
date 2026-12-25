/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What an account can spend on Gregale-supplied models.
 */
export type AIModelBalance = {
  /**
   * Prepaid credit; negative after a refund of spent credit.
   */
  credit_millicents: number;
  /**
   * What the plan includes this UTC month.
   */
  allowance_millicents: number;
  allowance_used_millicents: number;
  /**
   * What the next calls can spend.
   */
  available_millicents: number;
  allowance_resets_at: string;
};

