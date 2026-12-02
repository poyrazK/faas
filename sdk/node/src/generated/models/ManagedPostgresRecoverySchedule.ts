/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
export type ManagedPostgresRecoverySchedule = {
  status: 'scheduled' | 'blocked';
  next_due_at: string;
  retry_at?: string;
  code?: string;
  next_action?: string;
  last_run_id?: string;
};

