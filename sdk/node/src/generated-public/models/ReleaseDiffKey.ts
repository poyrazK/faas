/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ReleaseDiffConfigOrigin } from './ReleaseDiffConfigOrigin.js';
/**
 * A configuration key that differs; values are never included.
 */
export type ReleaseDiffKey = {
  key: string;
  change: 'added' | 'removed' | 'changed';
  from_origin?: ReleaseDiffConfigOrigin;
  to_origin?: ReleaseDiffConfigOrigin;
};

