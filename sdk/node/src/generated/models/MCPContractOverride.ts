/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An audited permission for one breaking or unverified candidate (kind contract), one candidate with unreviewed high tool safety scan findings (kind tool_scan) or one that failed the listing's behavior checks (kind behavior).
 */
export type MCPContractOverride = {
  id: string;
  kind: 'contract' | 'tool_scan' | 'behavior';
  reason: string;
  created_by: string;
  created_at: string;
  expires_at: string;
  /**
   * The only deployment the override admits, when bound.
   */
  deployment_id?: string;
};

