/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { OrgMoveResponse } from './OrgMoveResponse.js';
/**
 * What a conversion moved into the personal account, one move per project or standalone app.
 */
export type OrgConvertResponse = {
  /**
   * Slug of the converted organization.
   */
  org: string;
  /**
   * Slug of the caller's personal account.
   */
  personal_org: string;
  moves: Array<OrgMoveResponse>;
  /**
   * How many of the organization's API keys were revoked, or would be on a dry run.
   */
  revoked_keys: number;
  /**
   * Set when nothing changed.
   */
  dry_run?: boolean;
};

