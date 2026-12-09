/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseTrafficDeployment } from './ReleaseTrafficDeployment.js';
/**
 * The observed production traffic weights for the releases in scope.
 */
export type ReleaseTrafficSnapshot = {
  observed_at: string;
  deployments: Array<ReleaseTrafficDeployment>;
};

