/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Completed app rehearsal evidence attached to a reviewed PostgreSQL restore switch.
 */
export type DatabaseRestoreSwitchRehearsal = {
  run_id: string;
  status: 'matched' | 'blocked';
  code: string;
  detail: string;
  next_action?: string;
  run_status?: string;
  http_status?: number;
  body_matched?: boolean;
  cleanup?: 'pending' | 'complete';
  finished_at?: string;
};

