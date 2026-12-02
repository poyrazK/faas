/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretGroup } from './SecretGroup.js';
/**
 * An owner's secret groups.
 */
export type SecretGroupsResponse = {
  groups: Array<SecretGroup>;
  /**
   * The plan's SecretGroupCountMax.
   */
  limit: number;
};

