/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One member's share of the team's usage.
 */
export type ConsumerTeamUsageMember = {
  member_id: string;
  email?: string;
  role: 'owner' | 'admin' | 'member';
  requests: number;
  errors: number;
  billable_units: number;
};

