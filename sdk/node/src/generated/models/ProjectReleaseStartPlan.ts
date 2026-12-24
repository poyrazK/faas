/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseStartApp } from './ProjectReleaseStartApp.js';
import type { ProjectReleaseStartBlocker } from './ProjectReleaseStartBlocker.js';
/**
 * Preview of a project's first production release set. It names variables and secrets, never their values.
 */
export type ProjectReleaseStartPlan = {
  project_slug: string;
  environment: string;
  /**
   * True when nothing blocks the start.
   */
  ready: boolean;
  /**
   * Send it back to start exactly this plan.
   */
  plan_hash: string;
  /**
   * How long a replaced release stays available.
   */
  ttl_seconds: number;
  apps: Array<ProjectReleaseStartApp>;
  blockers: Array<ProjectReleaseStartBlocker>;
};

