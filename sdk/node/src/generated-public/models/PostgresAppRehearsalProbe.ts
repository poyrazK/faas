/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Live response check made from the HTTP probe saved by an app recovery rehearsal.
 */
export type PostgresAppRehearsalProbe = {
  run_id: string;
  app: string;
  app_id: string;
  scope: string;
  project_id?: string;
  environment_id?: string;
  source_database_id: string;
  probe_path: string;
  expected_body_sha256: string;
};

