/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIDevelopmentCall } from './AIDevelopmentCall.js';
import type { AIDevelopmentToken } from './AIDevelopmentToken.js';
/**
 * An app's development credentials, their usage and recent calls.
 */
export type AIDevelopmentOverview = {
  tokens: Array<AIDevelopmentToken>;
  calls: Array<AIDevelopmentCall>;
};

