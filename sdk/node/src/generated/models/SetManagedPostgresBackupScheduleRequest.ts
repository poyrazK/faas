/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * UTC execution time and private bucket for scheduled database exports.
 */
export type SetManagedPostgresBackupScheduleRequest = {
  daily_at_utc: string;
  /**
   * App slug that owns the destination bucket.
   */
  bucket_app: string;
  bucket_id: string;
  /**
   * Opt into restoring new deliveries in a temporary database using standard provisioning capacity and usage. Omit to keep the existing setting. New schedules default to off.
   */
  verify_after_delivery?: boolean;
};

