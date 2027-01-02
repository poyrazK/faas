/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SandboxUsageCharge } from './SandboxUsageCharge.js';
import type { SandboxUsageEstimate } from './SandboxUsageEstimate.js';
/**
 * A sandbox session's measured use so far, across pauses and resumes, and its charge.
 */
export type SandboxUsage = {
  sandbox_id: string;
  measured_seconds: number;
  running_seconds: number;
  paused_seconds: number;
  frozen_seconds: number;
  gb_hours: number;
  peak_memory_mb: number;
  final: boolean;
  updated_at?: string;
  charge: SandboxUsageCharge;
  estimate: SandboxUsageEstimate;
};

