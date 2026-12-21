/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectBackupScheduleImpact } from './ProjectBackupScheduleImpact.js';
/**
 * A saved proposal with its digest, current schedule and projected impact.
 */
export type ProjectBackupScheduleChangePlan = {
  id: string;
  expires_at: string;
  current_daily_at_utc: string;
  bucket_app_id: string;
  bucket_id: string;
  minimum_headroom_seconds: number;
  impact: ProjectBackupScheduleImpact;
};

