/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseActivation } from './ProjectReleaseActivation.js';
import type { ProjectReleaseActivationChange } from './ProjectReleaseActivationChange.js';
import type { ProjectReleaseActivationImpact } from './ProjectReleaseActivationImpact.js';
import type { ProjectReleaseActivationPage } from './ProjectReleaseActivationPage.js';
import type { ProjectReleaseActivationRestoredWorkload } from './ProjectReleaseActivationRestoredWorkload.js';
import type { ProjectReleaseChangeTimeline } from './ProjectReleaseChangeTimeline.js';
import type { ProjectReleaseEnvironmentConfigDiff } from './ProjectReleaseEnvironmentConfigDiff.js';
import type { ProjectReleaseGatewayPolicyDiff } from './ProjectReleaseGatewayPolicyDiff.js';
import type { ProjectReleaseImpactTimeline } from './ProjectReleaseImpactTimeline.js';
import type { ProjectReleaseSealedVariableSummary } from './ProjectReleaseSealedVariableSummary.js';
import type { ReleaseDiffFeatureFlags } from './ReleaseDiffFeatureFlags.js';
/**
 * The workload and evidence changes associated with a recorded project release activation.
 */
export type ProjectReleaseActivationDiff = {
  project: string;
  environment: string;
  activation: ProjectReleaseActivation;
  against_activation?: ProjectReleaseActivation;
  intervening?: ProjectReleaseActivationPage;
  /**
   * Workloads whose deployment returned to the baseline after a verified intermediate membership change.
   */
  restored_workloads?: Array<ProjectReleaseActivationRestoredWorkload>;
  /**
   * Partial coverage represents recorded workload switches from older activations.
   */
  membership: 'complete' | 'partial';
  /**
   * Count of unchanged workloads when membership is complete.
   */
  unchanged_count?: number;
  workloads: Array<ProjectReleaseActivationChange>;
  impact?: ProjectReleaseActivationImpact;
  impact_timeline?: ProjectReleaseImpactTimeline;
  change_timeline?: ProjectReleaseChangeTimeline;
  /**
   * Redacted net changes between published flag bundles at the selected activations, or between the active activation and change_timeline.through for a since_activation review. Included when feature flags are enabled for these reviews.
   */
  feature_flags?: ReleaseDiffFeatureFlags;
  /**
   * Redacted net changes to published plain environment variables at the selected activations, or between the active activation and change_timeline.through for a since_activation review.
   */
  environment_config?: ProjectReleaseEnvironmentConfigDiff;
  /**
   * Redacted per-workload changes to saved gateway policy from activation through change_timeline.through in a since_activation review.
   */
  gateway_policy?: ProjectReleaseGatewayPolicyDiff;
  /**
   * Sealed variable mutation metadata grouped by key from activation through change_timeline.through in a since_activation review.
   */
  sealed_variables?: ProjectReleaseSealedVariableSummary;
};

