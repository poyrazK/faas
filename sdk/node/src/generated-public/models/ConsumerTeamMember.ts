/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One member of a consumer team (ADR-20261209184216).
 */
export type ConsumerTeamMember = {
  id: string;
  role: 'owner' | 'admin' | 'member';
  status: 'invited' | 'active' | 'removed';
  email?: string;
  /**
   * The member's own cap inside the shared pool; 0 is none.
   */
  monthly_unit_cap: number;
  invite_expires_at?: string;
  created_at: string;
  joined_at?: string;
  removed_at?: string;
};

