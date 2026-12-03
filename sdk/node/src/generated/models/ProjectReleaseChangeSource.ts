/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseChangeKind } from './ProjectReleaseChangeKind.js';
import type { ProjectReleaseImpactEvidence } from './ProjectReleaseImpactEvidence.js';
export type ProjectReleaseChangeSource = {
  kind: ProjectReleaseChangeKind;
  coverage: ProjectReleaseImpactEvidence;
  /**
   * Earliest covered time when the source has a known recording or retention boundary.
   */
  available_from?: string;
};

