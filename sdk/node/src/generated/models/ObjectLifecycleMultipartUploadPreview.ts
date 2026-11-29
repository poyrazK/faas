/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ObjectLifecycleMultipartUploadPreview = {
  /**
   * Gregale multipart session ID.
   */
  upload_id: string;
  key: string;
  created_at: string;
  rule_id: string;
  /**
   * Busy means an active session lease would defer abort admission.
   */
  status: 'eligible' | 'busy';
  /**
   * Tracked part reservations reclaimed after verified abort cleanup.
   */
  reserved_part_bytes: number;
};

