/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectBackupScheduleCandidate } from './ProjectBackupScheduleCandidate.js';
import type { ProjectBackupScheduleImpact } from './ProjectBackupScheduleImpact.js';
/**
 * Candidate daily start times ranked by their projected verification headroom.
 */
export type ProjectBackupScheduleRecommendations = {
  window_utc: string;
  minimum_headroom_seconds: number;
  status: 'recommended' | 'no_matching_time' | 'evidence_incomplete';
  /**
   * Highest ranked candidate that satisfies the headroom and evidence requirements.
   */
  recommended_daily_at_utc?: string;
  /**
   * Detailed protected environment evidence for the first ranked candidate.
   */
  impact: ProjectBackupScheduleImpact;
  candidates: Array<ProjectBackupScheduleCandidate>;
};

