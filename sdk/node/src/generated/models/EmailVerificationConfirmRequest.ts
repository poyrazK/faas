/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Body of `POST /v1/auth/verify-email/confirm`.
 */
export type EmailVerificationConfirmRequest = {
  /**
   * The `token` query value of the mailed verification link.
   */
  token: string;
  /**
   * The host of the link the token came from, when the caller had the whole link. A server with a platform domain refuses another Gregale's link with `409 verification_link_other_server`, without spending the token.
   */
  link_host?: string;
};

