/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Retained object deletion journal outcomes for this scan. Empty outcome groups are omitted from the parent summary.
 */
export type ObjectLifecycleObjectOutcomes = {
  /**
   * Completed permanent deletions of data objects or versions.
   */
  permanent_deletions: number;
  /**
   * Completed current-object expirations that created delete markers.
   */
  delete_markers_created: number;
  /**
   * Completed removals of expired delete markers.
   */
  expired_delete_markers_removed: number;
  /**
   * Completed removals of noncurrent delete markers.
   */
  noncurrent_delete_markers_removed: number;
  /**
   * Current-object expirations completed using a native generation fence without creating a marker.
   */
  current_expirations_without_marker: number;
  /**
   * Completed noncurrent version removals without a recorded target type.
   */
  unclassified_version_removals?: number;
  /**
   * Subset of completed version and marker removals whose receipt records explicit proof of exact-version absence.
   */
  exact_version_absences_verified: number;
  /**
   * Admitted deletions awaiting completion or confirmation.
   */
  pending: number;
  /**
   * Deletion receipts deferred by Object Lock during this scan.
   */
  deferred_by_object_lock: number;
};

