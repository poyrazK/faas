/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A committed move.
 */
export type OrgMoveResponse = {
  id: string;
  kind: 'project' | 'app';
  name: string;
  from_org: string;
  to_org: string;
  app_ids: Array<string>;
  created_at: string;
};

