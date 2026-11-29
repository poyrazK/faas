/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { CacheWakeRefillWindow } from './CacheWakeRefillWindow.js';
export type CacheWakeRefillImpact = {
  state: 'ready' | 'collecting' | 'baseline_unavailable' | 'unavailable' | 'low_traffic';
  before?: CacheWakeRefillWindow;
  after?: CacheWakeRefillWindow;
};

