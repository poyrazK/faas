/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One change of AI model credit.
 */
export type AIModelCreditEntry = {
  id: string;
  kind: 'purchase' | 'refund' | 'grant';
  amount_millicents: number;
  note?: string;
  created_at: string;
};

