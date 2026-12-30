/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AccountResponse } from '../models/AccountResponse.js';
import type { AgentActivityResponse } from '../models/AgentActivityResponse.js';
import type { AgentApprovalChannelsRequest } from '../models/AgentApprovalChannelsRequest.js';
import type { AgentApprovalChannelsResponse } from '../models/AgentApprovalChannelsResponse.js';
import type { AgentApprovalResponse } from '../models/AgentApprovalResponse.js';
import type { AgentApprovalSettingsRequest } from '../models/AgentApprovalSettingsRequest.js';
import type { AgentApprovalSettingsResponse } from '../models/AgentApprovalSettingsResponse.js';
import type { AgentApprovalsResponse } from '../models/AgentApprovalsResponse.js';
import type { AgentBudgetRequest } from '../models/AgentBudgetRequest.js';
import type { AgentBudgetResponse } from '../models/AgentBudgetResponse.js';
import type { AgentClientRequest } from '../models/AgentClientRequest.js';
import type { AgentConnectionLimitsRequest } from '../models/AgentConnectionLimitsRequest.js';
import type { AgentConnectionLimitsResponse } from '../models/AgentConnectionLimitsResponse.js';
import type { AgentConnectionsResponse } from '../models/AgentConnectionsResponse.js';
import type { AgentConnectionsRevokeAllResponse } from '../models/AgentConnectionsRevokeAllResponse.js';
import type { AgentGitHubActionsTrustRequest } from '../models/AgentGitHubActionsTrustRequest.js';
import type { AgentGitHubActionsTrustResponse } from '../models/AgentGitHubActionsTrustResponse.js';
import type { AgentHumanAnswer } from '../models/AgentHumanAnswer.js';
import type { AgentHumanInput } from '../models/AgentHumanInput.js';
import type { AgentMCPOAuthBinding } from '../models/AgentMCPOAuthBinding.js';
import type { AgentPlanMandateRequest } from '../models/AgentPlanMandateRequest.js';
import type { AgentPlanMandateResponse } from '../models/AgentPlanMandateResponse.js';
import type { AgentPlanUpgradeRequest } from '../models/AgentPlanUpgradeRequest.js';
import type { AgentUndoPlan } from '../models/AgentUndoPlan.js';
import type { AgentUndoRequest } from '../models/AgentUndoRequest.js';
import type { AgentUndoResult } from '../models/AgentUndoResult.js';
import type { APIKeyResponse } from '../models/APIKeyResponse.js';
import type { CreateKeyRequest } from '../models/CreateKeyRequest.js';
import type { CreateOrgAPIKeyRequest } from '../models/CreateOrgAPIKeyRequest.js';
import type { GraceWindowResponse } from '../models/GraceWindowResponse.js';
import type { ListOrgAPIKeysResponse } from '../models/ListOrgAPIKeysResponse.js';
import type { RotateKeyRequest } from '../models/RotateKeyRequest.js';
import type { RotateKeyResponse } from '../models/RotateKeyResponse.js';
import type { RotateOrgAPIKeyRequest } from '../models/RotateOrgAPIKeyRequest.js';
import type { RotateOrgAPIKeyResponse } from '../models/RotateOrgAPIKeyResponse.js';
import type { SetGraceWindowRequest } from '../models/SetGraceWindowRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class KeysService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List API keys (no plaintext).
   * @returns APIKeyResponse API key metadata on the account. Plaintext is never returned.
   * @throws ApiError
   */
  public static listKeys(): CancelablePromise<Array<APIKeyResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/keys',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Mint a new API key.
   * Returns the plaintext key **once**. The plaintext is never stored
   * and cannot be retrieved; subsequent GETs return only the prefix.
   *
   * @returns APIKeyResponse The new API key. **The plaintext is returned exactly once** — every subsequent GET returns only the prefix.
   * @throws ApiError
   */
  public static createKey({
    requestBody,
  }: {
    /**
     * Create a new API key for the authenticated account. Plaintext is returned exactly once in the 201 response and cannot be recovered later — store it immediately. rev2 for the scope vocabulary.
     */
    requestBody: CreateKeyRequest,
  }): CancelablePromise<APIKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/keys',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke an API key.
   * @returns void
   * @throws ApiError
   */
  public static deleteKey({
    id,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/keys/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the agents connected to the account.
   * The account's connected agents, newest first:
   * hosted MCP sign-ins, whose `mcp-login` keys the hosted MCP server
   * holds, and API keys with the `agent` scope. Only keys that still work
   * are listed. A hosted sign-in shows the client name its consent page
   * showed and the site the client was verified at, when known.
   *
   * @returns AgentConnectionsResponse The connected agents.
   * @throws ApiError
   */
  public static listAgentConnections(): CancelablePromise<AgentConnectionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Bind a guided execution OAuth connection to one hosted agent inbox.
   * Requires the agents capability, hosted OAuth actions and an unscoped personal administrator key. The OAuth resource must be the exact HTTPS MCP endpoint. Each tool call requires separate approval in the owner's dashboard.
   * @returns AgentMCPOAuthBinding The immutable inbox delegation.
   * @throws ApiError
   */
  public static bindHostedAgentMcpoAuth({
    id,
    requestBody,
  }: {
    /**
     * The authorized guided execution connection ID.
     */
    id: string,
    requestBody: AgentMCPOAuthBinding,
  }): CancelablePromise<AgentMCPOAuthBinding> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-tools/mcp/connections/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `The connection already has a different delegation.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List pending hosted agent questions for the signed-in account.
   * Requires the agents capability and app access. Use a dashboard session or a non-agent account key with deploy write scope.
   * @returns any Questions in earliest deadline order.
   * @throws ApiError
   */
  public static listAgentInputs(): CancelablePromise<{
    items: Array<AgentHumanInput>;
  }> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-tools/inputs',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * Answer one open hosted agent question.
   * Requires the same account and app access as listing. A reply supplies data only. It never approves an action.
   * @returns AgentHumanInput The answered question.
   * @throws ApiError
   */
  public static answerAgentInput({
    id,
    requestBody,
  }: {
    /**
     * The input_id returned by listAgentInputs for the pending question.
     */
    id: string,
    requestBody: {
      answer: AgentHumanAnswer;
    },
  }): CancelablePromise<AgentHumanInput> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-tools/inputs/{id}/answer',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
        422: `code: validation_failed | env_var_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `code: capacity_unavailable — no host headroom.
        Resource increases can return service_recovery_capacity_unavailable
        when enabled bare-metal service protection needs more recovery headroom.
        `,
      },
    });
  }
  /**
   * List agent approval requests.
   * With an agent connection's key: that agent's requests that needed a
   * person's approval, newest first. With any other credential: the
   * pending requests the caller may decide, those of agents they
   * connected and of agents acting in organizations they own or
   * administer. A person decides only on the review page.
   *
   * @returns AgentApprovalsResponse The approval requests.
   * @throws ApiError
   */
  public static listAgentApprovals(): CancelablePromise<AgentApprovalsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-approvals',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Show where the account's agents' approval requests also go.
   * The notification channels that get a message for each new approval
   * request of the account's agents, besides the email to the person
   * who connected the agent.
   *
   * @returns AgentApprovalChannelsResponse The account's approval channels.
   * @throws ApiError
   */
  public static getAgentApprovalChannels(): CancelablePromise<AgentApprovalChannelsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-approvals/channels',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Choose where the account's agents' approval requests also go.
   * Replaces the notification channels that get the account's agents'
   * approval requests. Name your own channels; an empty list leaves
   * email only. Needs an admin credential, so an agent cannot change
   * where its own requests go.
   *
   * @returns AgentApprovalChannelsResponse The channels now bound.
   * @throws ApiError
   */
  public static setAgentApprovalChannels({
    requestBody,
  }: {
    requestBody: AgentApprovalChannelsRequest,
  }): CancelablePromise<AgentApprovalChannelsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-approvals/channels',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Get an agent approval request.
   * An agent reads its own request to learn whether a person approved
   * it; a person reads one they may decide. Any other request answers
   * 404.
   *
   * @returns AgentApprovalResponse The approval request.
   * @throws ApiError
   */
  public static getAgentApproval({
    id,
  }: {
    /**
     * The approval request's id.
     */
    id: string,
  }): CancelablePromise<AgentApprovalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-approvals/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke every agent connected to the account.
   * Revokes the API key of every connected agent; each must sign in
   * again. Needs an admin credential. Audits `key.revoked` with reason
   * `agent_disconnected` for each key and `agent_connections.revoke_all`
   * with the count.
   *
   * @returns AgentConnectionsRevokeAllResponse How many connections were revoked.
   * @throws ApiError
   */
  public static revokeAllAgentConnections(): CancelablePromise<AgentConnectionsRevokeAllResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-connections/revoke_all',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Name the client of the calling hosted MCP key.
   * Called by the hosted MCP server after a browser sign-in, with the
   * connection's own `mcp-login` key. Any other credential is refused.
   * The first name wins.
   *
   * @returns void
   * @throws ApiError
   */
  public static nameAgentClient({
    requestBody,
  }: {
    requestBody: AgentClientRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-connections/self',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke the calling hosted MCP key.
   * Called by the hosted MCP server when a connection ends (consent
   * denied, or the connection revoked or expired), with that connection's
   * own `mcp-login` key. Any other credential is refused.
   *
   * @returns void
   * @throws ApiError
   */
  public static disconnectAgent(): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agent-connections/self',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the calling agent's own activity.
   * The write requests (POST, PUT, PATCH, DELETE) the calling agent key
   * made in the last 7 days, newest first. Only an agent key can call it;
   * a person reads an agent's log by its connection id.
   *
   * @returns AgentActivityResponse One page of the calling agent's write requests, newest first.
   * @throws ApiError
   */
  public static agentConnectionSelfActivity({
    before,
    limit,
    run,
  }: {
    /**
     * The `next_before` value of an earlier activity page; omit it for the newest rows.
     */
    before?: string,
    /**
     * Activity rows per page, 1 to 200. Default 50.
     */
    limit?: number,
    /**
     * Only the requests of this keyless CI run: its GitHub Actions run ID, every attempt included.
     */
    run?: number,
  }): CancelablePromise<AgentActivityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/self/activity',
      query: {
        'before': before,
        'limit': limit,
        'run': run,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the calling agent's own budget.
   * The monthly budget for always-on capacity that applies to the
   * calling agent key and what it committed this month. Only an agent key
   * can call it.
   *
   * @returns AgentBudgetResponse The calling agent's budget and spend.
   * @throws ApiError
   */
  public static agentConnectionSelfBudget(): CancelablePromise<AgentBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/self/budget',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a connected agent's budget.
   * The monthly budget for always-on capacity (warm instances, schedule
   * floors, prewarms) that applies to one of the account's agents, where
   * it comes from, and what the agent committed this month. Past the
   * budget, each change needs a person's approval. An agent key may read
   * only its own.
   *
   * @returns AgentBudgetResponse The agent's budget and spend.
   * @throws ApiError
   */
  public static agentConnectionBudget({
    id,
  }: {
    /**
     * API key id of the connected agent whose budget to read or set.
     */
    id: string,
  }): CancelablePromise<AgentBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/{id}/budget',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Set a connected agent's budget.
   * Sets the agent's monthly budget, makes it unlimited (an organization's
   * ceiling still applies) or returns it to the plan's default: half the
   * plan's default spend cap. Needs an admin credential; an agent cannot
   * change its own budget.
   *
   * @returns AgentBudgetResponse The agent's budget after the change.
   * @throws ApiError
   */
  public static setAgentConnectionBudget({
    id,
    requestBody,
  }: {
    /**
     * API key id of the connected agent whose budget to read or set.
     */
    id: string,
    requestBody: AgentBudgetRequest,
  }): CancelablePromise<AgentBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-connections/{id}/budget',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read which plan a connected agent may upgrade to without asking.
   * The plan mandate of one of the account's agents: the highest plan it
   * may move the account to without a person's approval, that plan's
   * monthly price, and when the mandate ends. `active` is false when the
   * agent has no mandate, or it expired. An agent key may read only its
   * own. Answers 404 on accounts without agent plan purchases.
   *
   * @returns AgentPlanMandateResponse The agent's plan mandate.
   * @throws ApiError
   */
  public static agentConnectionPlanMandate({
    id,
  }: {
    /**
     * API key id of the connected agent whose plan mandate to read or change; an agent key may use `self`.
     */
    id: string,
  }): CancelablePromise<AgentPlanMandateResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/{id}/plan-mandate',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Let a connected agent upgrade the plan without asking.
   * Lets the agent move the account to a higher plan, up to `max_plan`,
   * without a person's approval, until the mandate expires. It covers
   * upgrades only, and replaces a mandate the agent already has. The
   * account gets an email each time the agent uses it. Lowering or
   * cancelling the plan ends every mandate of the account. Needs an admin
   * credential, a verified email and a recent sign-in check, as a plan
   * change does. Answers 409 for an agent that acts in an organization or
   * for one app.
   *
   * @returns AgentPlanMandateResponse The agent's plan mandate after the change.
   * @throws ApiError
   */
  public static setAgentConnectionPlanMandate({
    id,
    requestBody,
  }: {
    /**
     * API key id of the connected agent whose plan mandate to read or change; an agent key may use `self`.
     */
    id: string,
    requestBody: AgentPlanMandateRequest,
  }): CancelablePromise<AgentPlanMandateResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-connections/{id}/plan-mandate',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Remove a connected agent's plan mandate.
   * Every plan upgrade the agent asks for needs a person's approval again.
   * Needs an admin credential. Removing a mandate the agent does not have
   * also answers 204.
   *
   * @returns void
   * @throws ApiError
   */
  public static clearAgentConnectionPlanMandate({
    id,
  }: {
    /**
     * API key id of the connected agent whose plan mandate to read or change; an agent key may use `self`.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agent-connections/{id}/plan-mandate',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Upgrade the account's plan as an agent.
   * Moves the calling agent's account to a higher plan. Only an agent key
   * can call it, and only for a personal account.
   *
   * A plan mandate that covers the plan lets the request through.
   * Otherwise it answers 428 `approval_required` with a link a person
   * opens to approve it, whatever kinds of approval the agent asks for;
   * repeat the same request after they approve.
   *
   * Payment works as for a plan change: a subscription is charged the
   * prorated difference now and the answer is 202 until the provider
   * confirms it, a declined charge answers 402, and an account without a
   * subscription gets 402 `payment_required` with a `checkout_url` for a
   * person to open. A 402 here never carries `billing_portal_url`: a person
   * opens the billing portal themselves. A plan that is not higher answers
   * 409. Repeating an accepted request with the same `Idempotency-Key`
   * returns the first answer, even after the plan changed. Answers 404 on
   * accounts without agent plan purchases.
   *
   * @returns AccountResponse The provider accepted the upgrade; the plan changes when it confirms payment.
   * @throws ApiError
   */
  public static agentUpgradePlan({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: AgentPlanUpgradeRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-connections/self/plan-upgrade',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: billing_past_due — account is suspended; pay invoice to resume.`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        428: `A person must approve this upgrade; \`agent_approval\` carries the review link.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the calling agent's own limits.
   * The runaway guardrails that apply to the calling agent key: open
   * sandboxes, open sandboxes per keyless CI run, writes a minute, the
   * failure breaker and any pause. Only an agent key can call it.
   *
   * @returns AgentConnectionLimitsResponse The calling agent's limits.
   * @throws ApiError
   */
  public static agentConnectionSelfLimits(): CancelablePromise<AgentConnectionLimitsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/self/limits',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a connected agent's limits.
   * The runaway guardrails that apply to one of the account's agents:
   * the values in force, the plan's defaults and ceilings, the agent's
   * own settings and any pause. Past a limit, the agent's request answers
   * 429. An agent key may read only its own.
   *
   * @returns AgentConnectionLimitsResponse The agent's limits.
   * @throws ApiError
   */
  public static agentConnectionLimits({
    id,
  }: {
    /**
     * API key id of the connected agent whose limits to read or set.
     */
    id: string,
  }): CancelablePromise<AgentConnectionLimitsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/{id}/limits',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Set a connected agent's limits or resume it.
   * Changes the agent's limits within the plan's ceilings. A field left
   * out keeps its setting; null returns it to the plan's default; default
   * returns every limit to the defaults; resume ends a pause the failure
   * breaker started. Needs an admin credential; an agent cannot change its
   * own limits.
   *
   * @returns AgentConnectionLimitsResponse The agent's limits after the change.
   * @throws ApiError
   */
  public static setAgentConnectionLimits({
    id,
    requestBody,
  }: {
    /**
     * API key id of the connected agent whose limits to read or set.
     */
    id: string,
    requestBody: AgentConnectionLimitsRequest,
  }): CancelablePromise<AgentConnectionLimitsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-connections/{id}/limits',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Let a GitHub Actions workflow run as a connected agent without a stored key.
   * Keyless CI. Runs of one repository's workflow on
   * one branch may exchange their GitHub Actions OIDC token (audience
   * `gregale`) at `POST /v1/auth/oidc/exchange` with capability `agent`
   * and this connection's id for an hour's `fp_run_` token. That token
   * acts as the connection's agent key: its scopes, approvals, budget and
   * activity apply, and revoking the connection stops it. Pull request
   * runs are refused. Replaces the connection's previous trust. Needs an
   * admin credential; only an agent key connection takes one.
   *
   * @returns AgentGitHubActionsTrustResponse The connection's trust.
   * @throws ApiError
   */
  public static setAgentConnectionGitHubActions({
    id,
    requestBody,
  }: {
    /**
     * API key id of the agent key connection.
     */
    id: string,
    requestBody: AgentGitHubActionsTrustRequest,
  }): CancelablePromise<AgentGitHubActionsTrustResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-connections/{id}/github-actions',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read what a connected agent asks a person to approve.
   * The kinds of action this agent must have a person approve before
   * Gregale carries them out, and where that comes from: the
   * connection's own choice, the account's default or the platform
   * default (billing changes only). An organization's floor is
   * included. An agent key may read only its own.
   *
   * @returns AgentApprovalSettingsResponse The agent's approval setting.
   * @throws ApiError
   */
  public static agentConnectionApprovals({
    id,
  }: {
    /**
     * API key id of the connected agent.
     */
    id: string,
  }): CancelablePromise<AgentApprovalSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/{id}/approvals',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Choose what a connected agent asks a person to approve.
   * Sets the connection's own approval categories, overriding the
   * account's default. Needs an admin credential; an agent cannot change
   * its own. An organization's floor and the agent's budget still apply.
   *
   * @returns AgentApprovalSettingsResponse The agent's approval setting after the change.
   * @throws ApiError
   */
  public static setAgentConnectionApprovals({
    id,
    requestBody,
  }: {
    /**
     * API key id of the connected agent.
     */
    id: string,
    requestBody: AgentApprovalSettingsRequest,
  }): CancelablePromise<AgentApprovalSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/agent-connections/{id}/approvals',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Make a connected agent follow the account's approval default.
   * Forgets the connection's own approval categories, so it follows the
   * account's default again. Needs an admin credential.
   *
   * @returns AgentApprovalSettingsResponse The agent's approval setting after the reset.
   * @throws ApiError
   */
  public static resetAgentConnectionApprovals({
    id,
  }: {
    /**
     * API key id of the connected agent.
     */
    id: string,
  }): CancelablePromise<AgentApprovalSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agent-connections/{id}/approvals',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read what the account's agents ask a person to approve.
   * The approval categories of every agent connection that did not
   * choose its own: the account's default when it set one, otherwise
   * the platform default, which asks only before billing changes.
   *
   * @returns AgentApprovalSettingsResponse The account's approval default.
   * @throws ApiError
   */
  public static accountAgentApprovals(): CancelablePromise<AgentApprovalSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/agent-approvals',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Choose what the account's agents ask a person to approve.
   * Sets the approval categories of every agent connection of the
   * account that did not choose its own, existing ones included. Needs
   * an admin credential; agents cannot change it.
   *
   * @returns AgentApprovalSettingsResponse The account's approval default after the change.
   * @throws ApiError
   */
  public static setAccountAgentApprovals({
    requestBody,
  }: {
    requestBody: AgentApprovalSettingsRequest,
  }): CancelablePromise<AgentApprovalSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/account/agent-approvals',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Return the account's agents to the platform approval default.
   * Forgets the account's default, so agent connections that did not
   * choose their own ask only before billing changes. Needs an admin
   * credential.
   *
   * @returns AgentApprovalSettingsResponse The account's approval default after the reset.
   * @throws ApiError
   */
  public static resetAccountAgentApprovals(): CancelablePromise<AgentApprovalSettingsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/account/agent-approvals',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Plan undoing the calling agent's own changes.
   * An agent key plans an undo of its own changes, like a person's plan.
   * Applying it needs a person's approval when the connection asks
   * approval for undo or production changes.
   *
   * @returns AgentUndoPlan The undo plan.
   * @throws ApiError
   */
  public static planSelfAgentUndo({
    requestBody,
  }: {
    requestBody: AgentUndoRequest,
  }): CancelablePromise<AgentUndoPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-connections/self/undo/plan',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Undo the calling agent's own changes, once a person approves.
   * An agent key applies a reviewed undo of its own changes. It always
   * waits for a person's approval: the first call answers 428
   * approval_required with the request to wait on (category undo, bound
   * to this body and so to the plan digest); after the approval, the same
   * call applies it once.
   *
   * @returns AgentUndoResult What the undo did to each change.
   * @throws ApiError
   */
  public static applySelfAgentUndo({
    requestBody,
  }: {
    requestBody: AgentUndoRequest,
  }): CancelablePromise<AgentUndoResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-connections/self/undo',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Plan undoing a connected agent's changes.
   * Lists the agent's changes the request selects, newest first (by
   * default those of the last 24 hours; changes are kept 7 days), with
   * what undoing each will do: undo it, leave it because it cannot be
   * undone or because someone changed it again since, or nothing because
   * it was already undone. Apply the plan with its plan_digest. An agent
   * key cannot plan or apply an undo.
   *
   * @returns AgentUndoPlan The undo plan for the connected agent.
   * @throws ApiError
   */
  public static planAgentUndo({
    id,
    requestBody,
  }: {
    /**
     * API key id of the connected agent whose changes to undo.
     */
    id: string,
    requestBody: AgentUndoRequest,
  }): CancelablePromise<AgentUndoPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-connections/{id}/undo/plan',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Undo a connected agent's changes.
   * Applies a reviewed plan: the same request with the plan's
   * plan_digest. Changes are undone newest first through the same API
   * the agent used, as the caller; a change that cannot be undone leaves
   * the older changes of its resource as they are. 409 when the changes
   * or their state differ from the plan. Needs an admin credential.
   *
   * @returns AgentUndoResult What the undo did to each of the connected agent's changes.
   * @throws ApiError
   */
  public static applyAgentUndo({
    id,
    requestBody,
  }: {
    /**
     * API key id of the connected agent whose changes are undone.
     */
    id: string,
    requestBody: AgentUndoRequest,
  }): CancelablePromise<AgentUndoResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/agent-connections/{id}/undo',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read a connected agent's activity.
   * The write requests one of the account's agents made in the last 7
   * days, newest first: when, method, path, response status and the
   * approval request it went through on. Reads and requests the approval
   * gate answered are not listed. An agent key may read only its own.
   *
   * @returns AgentActivityResponse One page of the connected agent's write requests, newest first.
   * @throws ApiError
   */
  public static agentConnectionActivity({
    id,
    before,
    limit,
    run,
  }: {
    /**
     * API key id of the connected agent whose activity to read.
     */
    id: string,
    /**
     * The `next_before` value of an earlier activity page; omit it for the newest rows.
     */
    before?: string,
    /**
     * Activity rows per page, 1 to 200. Default 50.
     */
    limit?: number,
    /**
     * Only the requests of this keyless CI run: its GitHub Actions run ID, every attempt included.
     */
    run?: number,
  }): CancelablePromise<AgentActivityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/agent-connections/{id}/activity',
      path: {
        'id': id,
      },
      query: {
        'before': before,
        'limit': limit,
        'run': run,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke one connected agent.
   * Revokes the agent's API key; the agent must sign in again. Needs an
   * admin credential. Revoking it again succeeds; an id that is not one of
   * the account's connected agents is 404.
   *
   * @returns void
   * @throws ApiError
   */
  public static revokeAgentConnection({
    id,
  }: {
    /**
     * The connected agent's API key id.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/agent-connections/{id}',
      path: {
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Rotate an API key.
   * Mints a new key (status='active') and demotes the old key in
   * a single transaction. The new key
   * inherits the predecessor's label + scopes so the customer's
   * CI config does not need to chase a label change.
   *
   * The old key's `expires_at` is OVERWRITTEN to the grace
   * deadline (now + grace_window_days, where grace_window_days
   * resolves from the per-account override or the 7-day plan
   * default). Status flips to 'grace' for the window, then to
   * 'revoked' at the deadline. Setting
   * `accounts.key_grace_window_days = 0` makes rotation atomic
   * (old key revoked immediately). The optional body's
   * `grace_window_days` overrides the window for this rotation
   * only; send `0` to revoke a leaked key at once.
   *
   * Returns the new plaintext exactly once — the old plaintext
   * is not re-issued (we only store the SHA-256 hash). The
   * customer's CI script captures the new plaintext at the
   * moment of rotation and uses the new key thereafter; the old
   * key remains valid only for the grace window.
   *
   * Quota: rotation is quota-neutral (-1 +1 = 0 net). A
   * customer AT the per-account cap can still rotate.
   *
   * @returns RotateKeyResponse New key minted, old key now in 'grace' (or 'revoked' if grace_window_days=0).
   * @throws ApiError
   */
  public static rotateKey({
    id,
    requestBody,
  }: {
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody?: RotateKeyRequest,
  }): CancelablePromise<RotateKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/keys/{id}/rotate',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        404: `No such key, or the key is already revoked.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List the agents acting in an organization.
   * Hosted MCP connections bound to the organization and its API keys
   * with the `agent` scope that still work, newest first, with the
   * member who connected each. Owners and admins only.
   *
   * @returns AgentConnectionsResponse The organization's connected agents.
   * @throws ApiError
   */
  public static listOrgAgentConnections({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AgentConnectionsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/agent-connections',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke every agent acting in an organization.
   * Revokes the API key of every agent acting in the organization; each
   * must sign in again. Owners and admins only. Each revocation is
   * recorded in the organization's activity.
   *
   * @returns AgentConnectionsRevokeAllResponse How many of the organization's connections were revoked.
   * @throws ApiError
   */
  public static revokeAllOrgAgentConnections({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<AgentConnectionsRevokeAllResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/agent-connections/revoke_all',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Plan undoing the changes of an agent acting in an organization.
   * The organization's variant of planning an undo, for its owners and
   * admins.
   *
   * @returns AgentUndoPlan The undo plan for the organization agent.
   * @throws ApiError
   */
  public static planOrgAgentUndo({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API key id of the organization agent whose changes to undo.
     */
    id: string,
    requestBody: AgentUndoRequest,
  }): CancelablePromise<AgentUndoPlan> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/agent-connections/{id}/undo/plan',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Undo the changes of an agent acting in an organization.
   * The organization's variant of applying a reviewed undo plan, for its
   * owners and admins.
   *
   * @returns AgentUndoResult What the undo did to each of the organization agent's changes.
   * @throws ApiError
   */
  public static applyOrgAgentUndo({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API key id of the organization agent whose changes are undone.
     */
    id: string,
    requestBody: AgentUndoRequest,
  }): CancelablePromise<AgentUndoResult> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/agent-connections/{id}/undo',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the activity of an agent acting in an organization.
   * The write requests an agent acting in the organization made in the
   * last 7 days, newest first. Owners and admins only; an id that is not
   * one of the organization's agents is 404.
   *
   * @returns AgentActivityResponse One page of the organization agent's write requests, newest first.
   * @throws ApiError
   */
  public static orgAgentConnectionActivity({
    slug,
    id,
    before,
    limit,
    run,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API key id of the organization agent whose activity to read.
     */
    id: string,
    /**
     * The `next_before` value of an earlier activity page; omit it for the newest rows.
     */
    before?: string,
    /**
     * Activity rows per page, 1 to 200. Default 50.
     */
    limit?: number,
    /**
     * Only the requests of this keyless CI run: its GitHub Actions run ID, every attempt included.
     */
    run?: number,
  }): CancelablePromise<AgentActivityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/agent-connections/{id}/activity',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'before': before,
        'limit': limit,
        'run': run,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke one agent acting in an organization.
   * Revokes the agent's API key; the agent must sign in again. Owners and
   * admins only. An id that is not one of the organization's agents is
   * 404.
   *
   * @returns void
   * @throws ApiError
   */
  public static revokeOrgAgentConnection({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The API key id of an agent acting in the organization.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/agent-connections/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * List API keys minted against the active org.
   * Returns every key the org owns (active + grace + revoked).
   * Mirrors `GET /v1/keys`; the canonical path. The `org_id`
   * on every row will match `{slug}` because the store filters
   * server-side on the loaded membership.
   *
   * @returns ListOrgAPIKeysResponse Org-scoped API key list.
   * @throws ApiError
   */
  public static listOrgApiKeys({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ListOrgAPIKeysResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/keys',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `Org slug not found, or caller has no membership.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Mint a new API key for the active org.
   * Returns the plaintext exactly once (same as `POST /v1/keys`).
   * The new row's `org_id` is the loaded membership's org; personal
   * orgs are mintable (the `org_personal_immutable` 409 applies to
   * mutations on the org row, not key mints against it).
   *
   * @returns APIKeyResponse New API key minted against the org.
   * @throws ApiError
   */
  public static createOrgApiKey({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateOrgAPIKeyRequest,
  }): CancelablePromise<APIKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/keys',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid body (unknown scope, label too long).`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `Active-org header missing or unknown; caller has no membership on the resolved slug.`,
        429: `Per-account key quota (\`api.Plan.KeysMax\`) reached.`,
      },
    });
  }
  /**
   * Fetch a single API key by id (org-scoped).
   * Lookup mirror of `GET /v1/keys/{id}`; this path is the canonical
   * single-key read. The response is the standard `APIKeyResponse` (no
   * plaintext). Cross-org probes collapse to 404.
   *
   * @returns APIKeyResponse Single API key.
   * @throws ApiError
   */
  public static getOrgApiKey({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<APIKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/keys/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `Key id not in org, or org slug not found.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Revoke an API key (org-scoped).
   * Soft-delete mirror of `DELETE /v1/keys/{id}`. Status flips to
   * 'revoked'; subsequent bearer-auth attempts hit `ErrAPIKeyRevoked`
   * (401 unauthenticated). The audit row carries `org_id`.
   *
   * @returns void
   * @throws ApiError
   */
  public static revokeOrgApiKey({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/keys/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `Key id not in this org, or active-org slug not found.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Rotate an API key (org-scoped).
   * Org-scoped counterpart of `POST /v1/keys/{id}/rotate`. Mints a
   * new key (status='active') and demotes the predecessor into the
   * grace window in one transaction. The new key inherits the
   * predecessor's `org_id` — rotation never silently rebinds across
   * orgs. Quota is neutral (-1 +1 = 0).
   *
   * @returns RotateOrgAPIKeyResponse New key minted, predecessor in 'grace' (or 'revoked' if grace_window_days=0).
   * @throws ApiError
   */
  public static rotateOrgApiKey({
    slug,
    id,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * 32-hex-char opaque ID (NOT canonical UUID).
     */
    id: string,
    requestBody?: RotateOrgAPIKeyRequest,
  }): CancelablePromise<RotateOrgAPIKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/keys/{id}/rotate',
      path: {
        'slug': slug,
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `Key id not in org, or org slug not found, or predecessor already revoked.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Read the per-account rotation grace-window override.
   * Returns the customer's current override (the value stored in
   * `accounts.key_grace_window_days`) and the plan default
   * alongside. `days=null` means "no override" — the rotation
   * handler uses the plan default (api.DefaultAPIKeyGraceWindowDays = 7).
   *
   * @returns GraceWindowResponse Current override + plan default.
   * @throws ApiError
   */
  public static getGraceWindow(): CancelablePromise<GraceWindowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/keys/grace_window_days',
      errors: {
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
      },
    });
  }
  /**
   * Set the per-account rotation grace-window override.
   * Writes the override and invalidates the in-process cache so
   * the next rotation observes the new value. `days=0` is atomic
   * rotation (no grace); `days=null` (or omission) clears the
   * override and falls back to the plan default.
   * A failed save returns retryable 503 without invalidating the cache
   * or emitting a successful change audit event.
   *
   * @returns GraceWindowResponse Override applied.
   * @throws ApiError
   */
  public static setGraceWindow({
    requestBody,
  }: {
    requestBody: SetGraceWindowRequest,
  }): CancelablePromise<GraceWindowResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/keys/grace_window_days',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Invalid body (negative days, or more than 30).`,
        401: `code: unauthorized`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
}
