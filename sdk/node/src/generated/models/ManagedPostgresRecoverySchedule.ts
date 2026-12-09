/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The next scheduled recovery drill and any blocker that delays it.
 */
export type ManagedPostgresRecoverySchedule = {
  status: 'scheduled' | 'blocked';
  next_due_at: string;
  retry_at?: string;
  code?: string;
  next_action?: string;
  last_run_id?: string;
};

