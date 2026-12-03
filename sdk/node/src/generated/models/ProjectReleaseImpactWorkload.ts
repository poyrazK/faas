/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseImpactBreakingChange } from './ProjectReleaseImpactBreakingChange.js';
import type { ProjectReleaseImpactCoverage } from './ProjectReleaseImpactCoverage.js';
import type { ProjectReleaseImpactPostgresSwitch } from './ProjectReleaseImpactPostgresSwitch.js';
/**
 * Observed API, PostgreSQL, and release task impact for a changed workload.
 */
export type ProjectReleaseImpactWorkload = {
  app_id: string;
  coverage: ProjectReleaseImpactCoverage;
  /**
   * Total verified breaking changes. The list of examples may be capped.
   */
  api_breaking_count: number;
  api_breaking?: Array<ProjectReleaseImpactBreakingChange>;
  postgres_switches?: Array<ProjectReleaseImpactPostgresSwitch>;
  /**
   * Observed outcome of the target deployment's release task.
   */
  release_task_status?: 'not_configured' | 'pending' | 'not_run' | 'unavailable' | 'queued' | 'restoring' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'cancelled';
};

