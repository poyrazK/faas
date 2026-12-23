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
  kind: 'first_git_preview' | 'release' | 'release_approval' | 'environment_promotion' | 'agent_approval' | 'scheduled_release';
  /**
   * First Git preview operation to continue.
   */
  operation_id?: string;
  /**
   * The agent approval request, release schedule or environment promotion the item names.
   */
  id?: string;
  /**
   * Project slug of an environment promotion.
   */
  project?: string;
  /**
   * Target environment of an environment promotion.
   */
  environment?: string;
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

