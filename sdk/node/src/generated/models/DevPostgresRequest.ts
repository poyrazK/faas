/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Opts the developer environment into an isolated managed PostgreSQL database.
 */
export type DevPostgresRequest = {
  /**
   * Optional placement region; omitted uses the platform default. Refused with source_database_id, because a copy lives in its source's region.
   */
  region?: string;
  /**
   * Starts the developer database as a copy of this managed PostgreSQL database, whose previews setting must be copy or masked. The copy is taken once and is purged with the environment.
   */
  source_database_id?: string;
};

