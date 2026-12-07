/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretGroupValue } from './SecretGroupValue.js';
import type { SecretGroupValueVersion } from './SecretGroupValueVersion.js';
/**
 * A group key's current metadata and its retained earlier values, newest first.
 */
export type SecretGroupValueVersionsResponse = {
  group: string;
  key: string;
  current?: SecretGroupValue;
  versions: Array<SecretGroupValueVersion>;
};

