/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AIDevelopmentToken } from './AIDevelopmentToken.js';
/**
 * Newly issued development credential; the secret is shown once.
 */
export type AIDevelopmentSecret = {
  access_token: AIDevelopmentToken;
  /**
   * Returned only on creation.
   */
  token: string;
};

