/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An active multipart upload evaluated against a draft abort rule.
 */
export type ObjectLifecycleMultipartUploadPreview = {
  /**
   * Gregale multipart session ID.
   */
  upload_id: string;
  key: string;
  created_at: string;
  rule_id: string;
  /**
   * Busy indicates an active upload lease, an undrained signed part URL, or a pending part write.
   */
  status: 'eligible' | 'busy';
  /**
   * Tracked part reservations reclaimed after verified abort cleanup.
   */
  reserved_part_bytes: number;
};

