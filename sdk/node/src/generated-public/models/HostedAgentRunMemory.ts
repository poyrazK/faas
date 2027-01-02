/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One fact a hosted agent keeps between runs.
 */
export type HostedAgentRunMemory = {
  id: string;
  tenant_id?: string;
  text: string;
  state: 'active' | 'pending';
  run_id: string;
  replaces?: string;
  decided_by?: string;
  created_at: string;
  confirmed_at: string;
  expires_at: string;
};

