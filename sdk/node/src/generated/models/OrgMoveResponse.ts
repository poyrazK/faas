/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A committed move, or what a dry run would move. A dry run records nothing, so it has no id or created_at.
 */
export type OrgMoveResponse = {
  id?: string;
  kind: 'project' | 'app';
  name: string;
  from_org: string;
  to_org: string;
  app_ids: Array<string>;
  /**
   * Managed PostgreSQL databases that moved with the apps.
   */
  database_ids: Array<string>;
  created_at?: string;
  /**
   * Slugs of the apps that moved, in `app_ids` order.
   */
  apps?: Array<string>;
  /**
   * Names of the databases that moved, in `database_ids` order.
   */
  databases?: Array<string>;
  /**
   * Set when the request was a dry run; nothing moved.
   */
  dry_run?: boolean;
};

