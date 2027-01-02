/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The source map of one script a deployment serves.
 */
export type IssueBrowserSourceMapUpload = {
  /**
   * Path that pages load the script from, without the host, such as /assets/app.js.
   */
  path: string;
  /**
   * SHA-256 of the script file.
   */
  bundle_sha256: string;
  /**
   * Source Map v3 file, plain or in sections, at most 8 MiB without its source text.
   */
  map: Record<string, any>;
};

