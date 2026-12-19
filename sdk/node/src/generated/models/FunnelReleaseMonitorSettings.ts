/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Funnel release monitor settings.
 */
export type FunnelReleaseMonitorSettings = {
  /**
   * Key of the saved production funnel.
   */
  report_key: string;
  /**
   * Notification channel owned by the account.
   */
  channel_id: string;
  /**
   * Absolute conversion-rate drop needed to notify.
   */
  threshold: number;
  /**
   * Required entrants in each one-day period.
   */
  min_entrants: number;
};

