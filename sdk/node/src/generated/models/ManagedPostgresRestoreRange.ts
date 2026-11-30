/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retention-based time bounds for a restore from the source database.
 */
export type ManagedPostgresRestoreRange = {
  /**
   * The later of database creation and the start of the window used to compute these bounds.
   */
  earliest: string;
  /**
   * Time at which the bounds were evaluated. The upper bound is exclusive.
   */
  latest: string;
};

