/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ProjectReleaseImpactEvidence } from './ProjectReleaseImpactEvidence.js';
/**
 * Evidence availability for each impact check on a project workload.
 */
export type ProjectReleaseImpactCoverage = {
  api_contract: ProjectReleaseImpactEvidence;
  runtime_postgres: ProjectReleaseImpactEvidence;
  migration_postgres: ProjectReleaseImpactEvidence;
  release_task: ProjectReleaseImpactEvidence;
};

