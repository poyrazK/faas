/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConsumerTeamUsageMember } from './ConsumerTeamUsageMember.js';
/**
 * Per-member usage over whole UTC months.
 */
export type ConsumerTeamUsageResponse = {
  from: string;
  to: string;
  members: Array<ConsumerTeamUsageMember>;
};

