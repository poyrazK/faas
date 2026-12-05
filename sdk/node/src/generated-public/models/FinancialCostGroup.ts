/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { FinancialCostGroupMeter } from './FinancialCostGroupMeter.js';
/**
 * One project, member or other bucket, largest net cost first. `id` is the project or account ID and is absent for a bucket that names no row.
 */
export type FinancialCostGroup = {
  id?: string;
  name: string;
  kind: 'project' | 'member' | 'automation' | 'job' | 'none' | 'deleted' | 'account';
  net_millicents: number;
  meters: Array<FinancialCostGroupMeter>;
};

