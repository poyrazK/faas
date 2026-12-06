/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A change held in a protected project environment until an owner or admin of the organization decides it.
 */
export type EnvironmentChange = {
  id: string;
  project: string;
  environment: string;
  /**
   * deploy is a release staged with no traffic that starts once approved.
   */
  kind: 'deploy';
  state: 'pending' | 'approved' | 'rejected' | 'superseded' | 'expired';
  app?: string;
  /**
   * The staged release a held deploy starts.
   */
  deployment?: string;
  /**
   * What the approver is shown, such as the release's source. Never a secret value.
   */
  summary?: Record<string, any>;
  requested_by: string;
  decided_by?: string;
  comment?: string;
  created_at: string;
  expires_at: string;
  decided_at?: string;
  /**
   * The change's page, where an owner or admin decides it.
   */
  url?: string;
  approve_command?: string;
};

