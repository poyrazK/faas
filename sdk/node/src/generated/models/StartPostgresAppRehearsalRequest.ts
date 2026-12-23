/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Reviewed source scope and HTTP probe for admitting a PostgreSQL app recovery rehearsal.
 */
export type StartPostgresAppRehearsalRequest = {
  approved: boolean;
  /**
   * Named environment selected for the new rehearsal. Omit to use the default binding.
   */
  scope?: string;
  /**
   * Project UUID reviewed before admitting a rehearsal for a named environment.
   */
  project_id?: string;
  /**
   * Environment UUID reviewed before admitting this rehearsal.
   */
  environment_id?: string;
  app_id: string;
  deployment_id: string;
  configuration_hash: string;
  /**
   * Runtime configuration fingerprint from the reviewed admission verdict. Required to submit a new rehearsal.
   */
  runtime_config_fingerprint?: string;
  source_database_id: string;
  source_binding_id: string;
  environment_key: string;
  point_in_time: string;
  probe_path: string;
  expected_body_sha256: string;
};

