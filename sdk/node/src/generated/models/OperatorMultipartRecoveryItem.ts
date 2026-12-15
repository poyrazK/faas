/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One upload awaiting or undergoing recovery, identified by Gregale IDs.
 */
export type OperatorMultipartRecoveryItem = {
  upload_id: string;
  account_id: string;
  app_id: string;
  bucket_id: string;
  operation: 'initiating' | 'completing' | 'completing_conditional' | 'aborting';
  first_failed_at?: string;
  last_error_code?: string;
  retry_at: string;
  lease_active: boolean;
};

