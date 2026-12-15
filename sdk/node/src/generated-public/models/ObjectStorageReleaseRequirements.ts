/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ObjectStorageReleaseRequirementsAdditionalProperty } from './ObjectStorageReleaseRequirementsAdditionalProperty.js';
/**
 * Managed environment prefix to required canary in the selected scope. Prefixes match ^[A-Z][A-Z0-9_]{0,47}$. read covers listing; read_write requires byte transfer; write and read_write require successful cleanup. A restored requirement records the reviewed probe fingerprint and expiry.
 */
export type ObjectStorageReleaseRequirements = Record<string, (ObjectStorageReleaseRequirementsAdditionalProperty | string)>;
