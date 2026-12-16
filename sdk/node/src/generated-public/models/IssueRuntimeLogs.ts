/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { IssueRuntimeLogLine } from './IssueRuntimeLogLine.js';
/**
 * A runtime failure occurrence's last log lines (ADR-20261215205834): pending until the instance's log archive is read, attached with up to 20 redacted lines from the five minutes before the failure (oldest first), or none when nothing was archived within 15 minutes. Present only in issue detail; never sent in webhooks, Slack, email or tracker tickets.
 */
export type IssueRuntimeLogs = {
  status: 'pending' | 'attached' | 'none';
  lines: Array<IssueRuntimeLogLine>;
};

