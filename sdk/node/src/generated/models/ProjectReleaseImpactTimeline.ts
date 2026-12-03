/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseConfigPublicationPage } from './ProjectReleaseConfigPublicationPage.js';
import type { ProjectReleaseFlagPublicationPage } from './ProjectReleaseFlagPublicationPage.js';
import type { ProjectReleaseGatewayEditPage } from './ProjectReleaseGatewayEditPage.js';
import type { ProjectReleaseImpactTimelineTransition } from './ProjectReleaseImpactTimelineTransition.js';
import type { ProjectReleaseSealedVariableChangePage } from './ProjectReleaseSealedVariableChangePage.js';
/**
 * Review of the target and intervening activations, newest first. Continuation pages exclude the target.
 */
export type ProjectReleaseImpactTimeline = {
  /**
   * Availability of full post-activation membership at the selected baseline for restoration checks.
   */
  baseline_membership: 'complete' | 'unavailable';
  items: Array<ProjectReleaseImpactTimelineTransition>;
  /**
   * Pass this cursor as intervening_before for the next page with the same selected activation pair.
   */
  next_before?: string;
  /**
   * First page on an authorized timeline review. Continuations use flag_before.
   */
  flag_publications?: ProjectReleaseFlagPublicationPage;
  /**
   * First page on a timeline review. Continuations use gateway_before.
   */
  gateway_edits?: ProjectReleaseGatewayEditPage;
  /**
   * First page on a timeline review. Continuations use config_before.
   */
  config_publications?: ProjectReleaseConfigPublicationPage;
  /**
   * First page of recorded shared sealed variable changes. Continuations use sealed_before.
   */
  sealed_variable_changes?: ProjectReleaseSealedVariableChangePage;
};

