/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseNotesDeliveryLast } from './ReleaseNotesDeliveryLast.js';
/**
 * Where an app's release notes are sent when a release takes over production.
 */
export type ReleaseNotesDelivery = {
  app: string;
  enabled: boolean;
  /**
   * Slack and email channels that still exist.
   */
  notify_channels: Array<string>;
  /**
   * App and account webhooks whose events name release.notes.ready.
   */
  webhooks: number;
  /**
   * Releases that took over before this are not announced.
   */
  enabled_at?: string;
  updated_by?: string;
  last?: ReleaseNotesDeliveryLast;
};

