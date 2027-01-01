/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CanaryAudience } from './CanaryAudience.js';
/**
 * A customer stage: only these customers get the new release first, then the canary continues to everyone. Preview.
 */
export type CanaryAudienceRequest = (CanaryAudience & {
  /**
   * Shortest time the stage lasts, from 5m to 24h; default 1h. The stage also waits for 20 requests from the chosen customers, and the release is aborted 24 hours after the set time without them.
   */
  duration?: string;
});

