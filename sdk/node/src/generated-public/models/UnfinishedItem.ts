/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { UnfinishedNext } from './UnfinishedNext.js';
/**
 * One flow in progress and the step that continues it.
 */
export type UnfinishedItem = {
  /**
   * The flow. New kinds may be added; skip unknown ones.
   */
  kind: 'first_git_preview' | 'release';
  /**
   * First Git preview operation to continue.
   */
  operation_id?: string;
  deployment_id?: string;
  /**
   * Slug of the app the flow deploys.
   */
  app?: string;
  /**
   * The flow's own status.
   */
  status: string;
  updated_at: string;
  /**
   * One line for people.
   */
  summary: string;
  next: UnfinishedNext;
};

