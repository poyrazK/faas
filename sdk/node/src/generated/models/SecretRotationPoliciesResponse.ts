/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretRotationPolicy } from './SecretRotationPolicy.js';
/**
 * An owner's rotation policies.
 */
export type SecretRotationPoliciesResponse = {
  policies: Array<SecretRotationPolicy>;
  /**
   * The owner default's interval in days; 0 when there is none.
   */
  default_days: number;
  /**
   * SecretRotationPolicyCountMax.
   */
  limit: number;
};

