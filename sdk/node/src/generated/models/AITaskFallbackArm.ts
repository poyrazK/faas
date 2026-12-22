/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AITaskFallbackGroup } from './AITaskFallbackGroup.js';
/**
 * A later position establishes observed fallback use, including a cached response. Without that evidence a task with incomplete settlement is unverified.
 */
export type AITaskFallbackArm = {
  primary_only: AITaskFallbackGroup;
  with_fallback: AITaskFallbackGroup;
  unverified: AITaskFallbackGroup;
  /**
   * Tasks with missing charges or incomplete settlement.
   */
  incomplete_settlements: number;
  logical_calls: number;
  fallback_calls: number;
  /**
   * Recorded charges on positions after the primary only.
   */
  backup_millicents: number;
  primary_retries: number;
  backup_retries: number;
  primary_cache_hits: number;
  backup_cache_hits: number;
};

