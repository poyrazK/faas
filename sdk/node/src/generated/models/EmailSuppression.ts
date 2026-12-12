/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * An address email skips: bounced, complained (never released) or manual.
 */
export type EmailSuppression = {
  address: string;
  reason: 'bounced' | 'complained' | 'manual';
  created_at: string;
};

