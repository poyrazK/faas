/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * POST /v1/orgs/{slug}/moves body.
 */
export type OrgMoveRequest = {
  /**
   * A project moves with every app in it; `app` moves one app that is not in a project.
   */
  kind: 'project' | 'app';
  /**
   * The project's slug in `from_org`, or the app's slug.
   */
  name: string;
  /**
   * Slug of the organization the project or app is in now, a personal account's included. Omitted, an app is found by its slug and a project in the caller's personal account.
   */
  from_org?: string;
  /**
   * Run every check and list what would move without moving it.
   */
  dry_run?: boolean;
};

