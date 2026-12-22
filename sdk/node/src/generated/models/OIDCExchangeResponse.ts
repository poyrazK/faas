/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Body for `POST /v1/auth/oidc/exchange` success response.
 */
export type OIDCExchangeResponse = {
  /**
   * Opaque bearer, format `fp_oidc_<48 hex>`, or `fp_run_<48 hex>` for the `agent` capability. Use in `Authorization: Bearer …` on routes allowed by the returned scope profile, or, for a run token, as its agent key.
   */
  bearer: string;
  /**
   * Seconds until the bearer expires (300 today).
   */
  expires_in: number;
  /**
   * Opaque row id (UUID). Useful for log correlation / audit reads.
   */
  token_id: string;
  /**
   * The scopes granted to this bearer. For an `agent` run token, the connection's scopes its requests may use.
   */
  scopes?: Array<string>;
};

