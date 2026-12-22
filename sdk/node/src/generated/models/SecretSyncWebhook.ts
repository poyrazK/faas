/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Where Doppler calls when the config changes, and the secret it signs the call with. Returned only by a create of a Doppler sync and by a webhook rotate.
 */
export type SecretSyncWebhook = {
  url: string;
  /**
   * The webhook signing secret. Paste it into Doppler; it is not shown again.
   */
  secret: string;
};

