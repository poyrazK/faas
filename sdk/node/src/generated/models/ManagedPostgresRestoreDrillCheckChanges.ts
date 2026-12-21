/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Check names and relative order changes, without input key values.
 */
export type ManagedPostgresRestoreDrillCheckChanges = {
  added: Array<string>;
  removed: Array<string>;
  modified: Array<string>;
  /**
   * The relative order of retained checks changed.
   */
  order_changed: boolean;
};

