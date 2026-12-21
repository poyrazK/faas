/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One metered call made with a development credential.
 */
export type AIDevelopmentCall = {
  id: string;
  token_id: string;
  model: string;
  environment: string;
  cost_millicents: number;
  /**
   * Null while reserved.
   */
  status: number | null;
  cached: boolean;
  created_at: string;
};

