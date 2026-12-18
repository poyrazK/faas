/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppTaskAttachInfo } from './AppTaskAttachInfo.js';
/**
 * One database task. attach is set only in the create response.
 */
export type PostgresDatabaseTask = {
  id: string;
  database_id: string;
  mode: 'read' | 'write';
  script_sha256: string;
  script_bytes: number;
  max_rows: number;
  timeout_seconds: number;
  status: 'queued' | 'starting' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'cancelled';
  exit_code?: number;
  failure_code?: string;
  failure_message?: string;
  cancel_requested_at?: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
  attach?: AppTaskAttachInfo;
};

