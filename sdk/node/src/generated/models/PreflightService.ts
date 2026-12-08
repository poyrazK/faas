/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PreflightFinding } from './PreflightFinding.js';
import type { PreflightLevel } from './PreflightLevel.js';
import type { PreflightProfile } from './PreflightProfile.js';
/**
 * One service of a multi-service repository, assessed on its own.
 */
export type PreflightService = {
  name: string;
  /**
   * How the service would reach Gregale: `build` is built from the
   * repository's source, `image` runs a published image as it is,
   * `proxy` is a reverse proxy Gregale's edge replaces (not deployed),
   * and `datastore` is a database or broker the app binds as a managed
   * or hosted service instead.
   *
   */
  kind: 'build' | 'image' | 'proxy' | 'datastore';
  /**
   * Repository-relative directory the service builds from; absent for the root and for services that build nothing.
   */
  path?: string;
  /**
   * Where the repository declares the service, e.g. "compose.yml: api".
   */
  source?: string;
  level: PreflightLevel;
  findings?: Array<PreflightFinding>;
  profile: PreflightProfile;
};

