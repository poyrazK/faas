/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AppHealthNextAction } from './AppHealthNextAction.js';
/**
 * Primary finding from the current assessment, with an exact evidence target when available.
 */
export type AppHealthTriage = {
  code: 'request_errors' | 'failed_release' | 'health_check_failed' | 'request_evidence_stale' | 'unconfirmed' | 'idle' | 'healthy' | 'health_check_warning' | 'stale' | 'unavailable';
  summary: string;
  observed_at?: string;
  next?: AppHealthNextAction;
};

