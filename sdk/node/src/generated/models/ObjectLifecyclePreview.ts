/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectLifecycleDeleteMarkerPreview } from './ObjectLifecycleDeleteMarkerPreview.js';
import type { ObjectLifecycleMultipartUploadPreview } from './ObjectLifecycleMultipartUploadPreview.js';
import type { ObjectLifecyclePreviewMatch } from './ObjectLifecyclePreviewMatch.js';
import type { ObjectLifecycleVersionPreview } from './ObjectLifecycleVersionPreview.js';
/**
 * Bounded evaluation of draft lifecycle rules against stored objects, versions and active multipart uploads.
 */
export type ObjectLifecyclePreview = {
  evaluated_at: string;
  /**
   * Current data objects evaluated within the bounded version listing.
   */
  scanned_objects: number;
  /**
   * Additional object entries, version history, or active uploads remain outside the preview.
   */
  partial: boolean;
  matches: Array<ObjectLifecyclePreviewMatch>;
  /**
   * Older data versions considered when enabled noncurrent expiration rules are present.
   */
  scanned_versions?: number;
  older_versions?: Array<ObjectLifecycleVersionPreview>;
  /**
   * Latest delete markers considered under applicable expiration rules.
   */
  scanned_delete_markers?: number;
  delete_markers?: Array<ObjectLifecycleDeleteMarkerPreview>;
  /**
   * Owned active multipart uploads checked when an enabled abort rule is present.
   */
  scanned_uploads?: number;
  multipart_uploads?: Array<ObjectLifecycleMultipartUploadPreview>;
};

