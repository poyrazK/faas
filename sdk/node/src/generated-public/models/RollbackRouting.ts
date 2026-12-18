/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Gateway acknowledgement of one routing generation.
 */
export type RollbackRouting = {
  generation: number;
  /**
   * One of awaiting_gateways, applied, expired or superseded.
   */
  status: string;
  expected_gateways: number;
  acknowledged_gateways: number;
  /**
   * When all expected gateways confirmed the split.
   */
  applied_at?: string;
};

