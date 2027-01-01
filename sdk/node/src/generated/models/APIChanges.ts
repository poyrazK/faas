/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIChange } from './APIChange.js';
/**
 * How the API of a deploy differs from the release that was serving.
 */
export type APIChanges = {
  deployment_id: string;
  status: 'clear' | 'breaking' | 'incomplete' | 'first_release' | 'no_baseline' | 'no_document' | 'unavailable' | 'not_checked';
  /**
   * The app's api_change_check when it was deployed.
   */
  policy?: 'warn' | 'block';
  /**
   * The release whose API it was compared with.
   */
  baseline_deployment_id?: string;
  /**
   * The OpenAPI file, relative to the source.
   */
  document?: string;
  changes: Array<APIChange>;
  /**
   * Every breaking change, also those not listed.
   */
  total: number;
  /**
   * Differences the check could not judge.
   */
  unclassified: number;
  /**
   * The deploy was told to go on with its changes.
   */
  accepted?: boolean;
  /**
   * Why the API was not compared.
   */
  note?: string;
  callers_status?: 'known' | 'not_on_plan' | 'unavailable';
  /**
   * Calls are counted from this time.
   */
  callers_since?: string;
  checked_at?: string;
};

