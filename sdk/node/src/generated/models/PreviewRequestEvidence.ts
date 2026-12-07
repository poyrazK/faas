/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DebugEvidenceLogLine } from './DebugEvidenceLogLine.js';
import type { PreviewRequestLookup } from './PreviewRequestLookup.js';
/**
 * Captured HTTP evidence and correlated runtime logs for one private preview request.
 */
export type PreviewRequestEvidence = (PreviewRequestLookup & {
  app_id: string;
  workload_app_id: string;
  trace_id: string;
  commit_sha: string;
  observed_at: string;
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD' | 'OPTIONS' | 'OTHER';
  http_status: number;
  latency_ms: number;
  logs: Array<DebugEvidenceLogLine>;
  logs_status: 'available' | 'empty' | 'unavailable';
  logs_truncated: boolean;
});

