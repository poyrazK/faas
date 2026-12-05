/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseEffectiveConfigKey } from './ProjectReleaseEffectiveConfigKey.js';
import type { ProjectReleaseImpactEvidence } from './ProjectReleaseImpactEvidence.js';
/**
 * Effective project and workload configuration changes, including masked and unknown keys.
 */
export type ProjectReleaseEffectiveConfigDiff = {
  app_id: string;
  app_slug: string;
  coverage: ProjectReleaseImpactEvidence;
  /**
   * Added, removed, or changed resolved values.
   */
  changed_count: number;
  /**
   * Keys with equal resolved value and a different source.
   */
  source_change_count: number;
  /**
   * Shared changes masked by unchanged workload overrides.
   */
  masked_count: number;
  /**
   * Known candidate keys with insufficient plain evidence.
   */
  unknown_count: number;
  keys: Array<ProjectReleaseEffectiveConfigKey>;
};

