/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { RouteReleaseVerdictSnapshot } from './RouteReleaseVerdictSnapshot.js';
/**
 * One page of saved verdicts for a candidate release, with a cursor to older records when available.
 */
export type RouteReleaseVerdictSnapshotPage = {
  items: Array<RouteReleaseVerdictSnapshot>;
  next_before?: string;
};

