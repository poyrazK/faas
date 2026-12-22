/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Safe receipt for the isolated developer database and its app binding. Credentials are injected into DATABASE_URL and never returned.
 */
export type DevPostgresResponse = {
  database_id: string;
  name: string;
  state: 'provisioning' | 'ready' | 'updating' | 'deleting' | 'failed' | 'deleted';
  binding_id: string;
  binding_state: 'provisioning' | 'ready' | 'deleting' | 'failed' | 'deleted';
  environment_key: string;
  /**
   * The release-only migration credential the database is also bound to. Absent from a control plane that binds none.
   */
  migration_environment_key?: string;
  /**
   * The managed database this one is a copy of. Absent when it is not a copy.
   */
  source_database_id?: string;
  /**
   * The point in time the copy holds. Absent when it is not a copy.
   */
  copied_at?: string;
};

