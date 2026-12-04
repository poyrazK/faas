/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Classified storage bytes from the same completed inventory as inventory_observed_at. Omitted when any data version could not be classified.
 */
export type ObjectVersionInventoryBreakdown = {
  /**
   * Bytes in current object data versions.
   */
  current_bytes: number;
  /**
   * Bytes in noncurrent object data versions.
   */
  retained_version_bytes: number;
  /**
   * Delete marker overhead counted toward storage.
   */
  delete_marker_bytes: number;
};

