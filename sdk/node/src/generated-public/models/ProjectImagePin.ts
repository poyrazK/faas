/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A Compose image tag and the digest the CLI resolved it to.
 */
export type ProjectImagePin = {
  /**
   * The image reference the Compose file names.
   */
  image: string;
  /**
   * The immutable digest reference the tag named when the release was planned.
   */
  digest: string;
};

