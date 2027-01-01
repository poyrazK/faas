/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One meter's part of a budget's known spending.
 */
export type FinancialBudgetMeterAmount = {
  meter: 'compute' | 'egress' | 'managed_postgres' | 'models' | 'object_storage' | 'provider_models';
  known_millicents: number;
};

