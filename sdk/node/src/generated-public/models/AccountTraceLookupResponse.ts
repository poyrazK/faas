/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AccountTraceAgentRun } from './AccountTraceAgentRun.js';
import type { AccountTraceInvocation } from './AccountTraceInvocation.js';
import type { AccountTraceLookupError } from './AccountTraceLookupError.js';
import type { AccountTraceMatch } from './AccountTraceMatch.js';
import type { DebugTelemetrySpan } from './DebugTelemetrySpan.js';
import type { LogQueryEvent } from './LogQueryEvent.js';
/**
 * Tenant-scoped distributed-trace correlation envelope.
 */
export type AccountTraceLookupResponse = {
  trace_id: string;
  generated_at: string;
  limit: number;
  matches: Array<AccountTraceMatch>;
  invocations: Array<AccountTraceInvocation>;
  logs: Array<LogQueryEvent>;
  logs_truncated: boolean;
  spans: Array<DebugTelemetrySpan>;
  spans_truncated: boolean;
  /**
   * The hosted agent runs of the trace.
   */
  agent_runs?: Array<AccountTraceAgentRun>;
  partial?: boolean;
  errors?: Array<AccountTraceLookupError>;
};

