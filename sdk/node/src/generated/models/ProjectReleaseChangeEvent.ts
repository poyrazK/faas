/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseChangeKind } from './ProjectReleaseChangeKind.js';
import type { ProjectReleaseConfigPublication } from './ProjectReleaseConfigPublication.js';
import type { ProjectReleaseFlagPublication } from './ProjectReleaseFlagPublication.js';
import type { ProjectReleaseGatewayEdit } from './ProjectReleaseGatewayEdit.js';
import type { ProjectReleaseImpactTimelineTransition } from './ProjectReleaseImpactTimelineTransition.js';
import type { ProjectReleaseSealedVariableChange } from './ProjectReleaseSealedVariableChange.js';
import type { ProjectReleaseWorkloadConfigDiff } from './ProjectReleaseWorkloadConfigDiff.js';
/**
 * Recorded event with evidence in the property matching its kind. IDs are unique within each kind.
 */
export type ProjectReleaseChangeEvent = {
  id: string;
  kind: ProjectReleaseChangeKind;
  recorded_at: string;
  activation?: ProjectReleaseImpactTimelineTransition;
  config?: ProjectReleaseConfigPublication;
  flag?: ProjectReleaseFlagPublication;
  gateway?: ProjectReleaseGatewayEdit;
  sealed?: ProjectReleaseSealedVariableChange;
  workload_config?: ProjectReleaseWorkloadConfigDiff;
};

