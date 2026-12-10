/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretGroup } from './SecretGroup.js';
import type { SecretGroupValue } from './SecretGroupValue.js';
/**
 * One secret group with its keys.
 */
export type SecretGroupResponse = {
  group: SecretGroup;
  values: Array<SecretGroupValue>;
  /**
   * The plan's SecretGroupKeyCountMax.
   */
  key_limit: number;
};

