/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A Compose config written into the app's filesystem at deploy time. A changed config deploys a new version.
 */
export type ConfigFile = {
  /**
   * Absolute path of the file in the app.
   */
  target: string;
  /**
   * File permission bits; omitted means 0444.
   */
  mode?: number;
  /**
   * The file's bytes, base64-encoded (at most 64 KiB).
   */
  content: string;
  /**
   * For a config declared with environment: or external:, the variable or app secret whose value guest-init writes at target before the app starts; content is then empty.
   */
  environment?: string;
};

