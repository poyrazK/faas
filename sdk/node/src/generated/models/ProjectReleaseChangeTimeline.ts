/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseChangeEvent } from './ProjectReleaseChangeEvent.js';
import type { ProjectReleaseChangeSource } from './ProjectReleaseChangeSource.js';
import type { ProjectReleaseConfigAdoption } from './ProjectReleaseConfigAdoption.js';
import type { ProjectReleaseEffectiveConfigSummary } from './ProjectReleaseEffectiveConfigSummary.js';
import type { ProjectReleaseGatewayEditBatch } from './ProjectReleaseGatewayEditBatch.js';
import type { ProjectReleaseWorkloadConfigAdoption } from './ProjectReleaseWorkloadConfigAdoption.js';
import type { ProjectReleaseWorkloadConfigSummary } from './ProjectReleaseWorkloadConfigSummary.js';
/**
 * Recorded changes in the selected activation window, newest first.
 */
export type ProjectReleaseChangeTimeline = {
  /**
   * Inclusive cutoff for changes since the selected activation. Pass as change_through to reopen this window.
   */
  through?: string;
  items: Array<ProjectReleaseChangeEvent>;
  sources: Array<ProjectReleaseChangeSource>;
  /**
   * Policy evidence for gateway edits on this page, matched by policy_batch_id.
   */
  gateway_policies?: Array<ProjectReleaseGatewayEditBatch>;
  /**
   * Current runtime evidence for config-filtered pages or pages with a config publication. Counts apply while the target graph is active.
   */
  runtime_config_adoption?: ProjectReleaseConfigAdoption;
  /**
   * Resolved plain inputs at the saved boundaries of a configuration review.
   */
  effective_config?: ProjectReleaseEffectiveConfigSummary;
  /**
   * Current boot-input observations for recorded workload keys in the selected since-activation window.
   */
  workload_config_adoption?: ProjectReleaseWorkloadConfigAdoption;
  /**
   * Saved workload configuration comparisons for the pinned since-activation window.
   */
  workload_config?: ProjectReleaseWorkloadConfigSummary;
  /**
   * Pass as change_before with the same activation window and change kind.
   */
  next_before?: string;
};

