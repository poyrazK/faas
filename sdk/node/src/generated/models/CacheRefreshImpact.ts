/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheRefreshImpactChange } from './CacheRefreshImpactChange.js';
import type { CacheRefreshImpactWindow } from './CacheRefreshImpactWindow.js';
/**
 * Mode-switch comparison with counts shown only when both windows have telemetry.
 */
export type CacheRefreshImpact = {
  state: 'baseline_unavailable' | 'collecting' | 'unavailable' | 'low_traffic' | 'traffic_changed' | 'ready';
  change?: CacheRefreshImpactChange;
  before?: CacheRefreshImpactWindow;
  after?: CacheRefreshImpactWindow;
};

