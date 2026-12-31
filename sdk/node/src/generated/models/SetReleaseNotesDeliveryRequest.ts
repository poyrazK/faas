/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The channels that get an app's release notes.
 */
export type SetReleaseNotesDeliveryRequest = {
  /**
   * Names of Slack or email channels. Empty sends to webhooks only.
   */
  notify_channels: Array<string>;
};

