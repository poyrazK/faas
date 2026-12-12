/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { GitHubCIRunInput } from './GitHubCIRunInput.js';
import type { GitHubProductionSmokeReport } from './GitHubProductionSmokeReport.js';
import type { PreviewBrowserCheckRequest } from './PreviewBrowserCheckRequest.js';
import type { StagedDeploymentCheckRequest } from './StagedDeploymentCheckRequest.js';
/**
 * Body for `POST /v1/auth/oidc/exchange`.
 */
export type OIDCExchangeRequest = {
  github_ci?: GitHubCIRunInput;
  /**
   * IdP identifier (`github`, `gitlab`, `circleci`, or generic `oidc`). Used for audit attribution only — the issuer is pinned in the JWT `iss` claim.
   */
  provider: string;
  /**
   * Raw IdP-issued JWT (the IdP token from `ACTIONS_ID_TOKEN_REQUEST_TOKEN` etc.).
   */
  token: string;
  /**
   * The `aud` claim the customer pinned in the action. Must match the trust policy's `audience` array verbatim.
   */
  aud: string;
  /**
   * Optional app slug for audit attribution. Empty skips the audit app attribution.
   */
  app?: string;
  /**
   * Optional closed OIDC capability profile. Omitting it requests a deploy bearer. `agent` exchanges a GitHub Actions token for an hour's `fp_run_` token acting as the agent connection named by `connection`.
   */
  capability?: 'environment-preflight' | 'preview-read' | 'preview-verify' | 'preview-browser-check' | 'production-smoke' | 'staged-deployment-check' | 'agent';
  /**
   * The agent connection (its API key id) the `agent` capability exchanges for. Only with capability `agent`.
   */
  connection?: string;
  /**
   * Narrows the `agent` run token to these of the connection's scopes. Each must be one the connection has; the token always keeps `agent` and `apps:read`. Omit to keep all of the connection's scopes. Only with capability `agent`.
   */
  scopes?: Array<string>;
  browser_check?: PreviewBrowserCheckRequest;
  production_smoke?: GitHubProductionSmokeReport;
  deployment_check?: StagedDeploymentCheckRequest;
};

