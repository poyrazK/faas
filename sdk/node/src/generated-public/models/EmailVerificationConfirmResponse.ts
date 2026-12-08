/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Result of `POST /v1/auth/verify-email/confirm`.
 */
export type EmailVerificationConfirmResponse = {
  status: 'verified' | 'already_verified';
  email?: string;
};

