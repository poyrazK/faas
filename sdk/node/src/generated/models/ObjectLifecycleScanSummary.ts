/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectLifecycleObjectOutcomes } from './ObjectLifecycleObjectOutcomes.js';
import type { ObjectLifecycleScan } from './ObjectLifecycleScan.js';
/**
 * Discovery progress and independent outcomes for lifecycle deletion and multipart cleanup.
 */
export type ObjectLifecycleScanSummary = {
  scan: ObjectLifecycleScan;
  /**
   * Admitted aborts still awaiting verified settlement.
   */
  pending_multipart_aborts: number;
  /**
   * Aborts that reached verified settlement.
   */
  verified_multipart_aborts: number;
  /**
   * Exact decimal total of tracked part reservations released by verified aborts. Omitted when any verified abort lacks a recorded release amount.
   */
  released_part_bytes?: string;
  object_outcomes?: ObjectLifecycleObjectOutcomes;
};

