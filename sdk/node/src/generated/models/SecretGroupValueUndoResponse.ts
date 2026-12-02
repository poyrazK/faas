/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { SecretGroupValue } from './SecretGroupValue.js';
import type { SecretGroupValueVersion } from './SecretGroupValueVersion.js';
/**
 * A group key after an undo, and the retained version it restored.
 */
export type SecretGroupValueUndoResponse = {
  group: string;
  value: SecretGroupValue;
  restored: SecretGroupValueVersion;
};

