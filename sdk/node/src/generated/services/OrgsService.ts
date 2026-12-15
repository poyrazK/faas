/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AccountOverageCapResponse } from '../models/AccountOverageCapResponse.js';
import type { AddOrgOwnerRequest } from '../models/AddOrgOwnerRequest.js';
import type { AgentActivityResponse } from '../models/AgentActivityResponse.js';
import type { AgentConnectionsResponse } from '../models/AgentConnectionsResponse.js';
import type { AgentConnectionsRevokeAllResponse } from '../models/AgentConnectionsRevokeAllResponse.js';
import type { AgentUndoPlan } from '../models/AgentUndoPlan.js';
import type { AgentUndoRequest } from '../models/AgentUndoRequest.js';
import type { AgentUndoResult } from '../models/AgentUndoResult.js';
import type { APIKeyResponse } from '../models/APIKeyResponse.js';
import type { ApplicationStandardAssignment } from '../models/ApplicationStandardAssignment.js';
import type { ApplicationStandardAssignmentList } from '../models/ApplicationStandardAssignmentList.js';
import type { ApplicationStandardEnrollment } from '../models/ApplicationStandardEnrollment.js';
import type { ApplicationStandardException } from '../models/ApplicationStandardException.js';
import type { ApplicationStandardExceptionList } from '../models/ApplicationStandardExceptionList.js';
import type { ApplicationStandardList } from '../models/ApplicationStandardList.js';
import type { ApplicationStandardLogDestination } from '../models/ApplicationStandardLogDestination.js';
import type { ApplicationStandardLogDestinationList } from '../models/ApplicationStandardLogDestinationList.js';
import type { ApplicationStandardOperation } from '../models/ApplicationStandardOperation.js';
import type { ApplicationStandardPublisher } from '../models/ApplicationStandardPublisher.js';
import type { ApplicationStandardPublisherList } from '../models/ApplicationStandardPublisherList.js';
import type { ApplicationStandardReview } from '../models/ApplicationStandardReview.js';
import type { ApplicationStandardReviewRequest } from '../models/ApplicationStandardReviewRequest.js';
import type { ApplicationStandardVersion } from '../models/ApplicationStandardVersion.js';
import type { AppResponse } from '../models/AppResponse.js';
import type { ApproveApplicationStandardExceptionRequest } from '../models/ApproveApplicationStandardExceptionRequest.js';
import type { ApproveApplicationStandardReviewRequest } from '../models/ApproveApplicationStandardReviewRequest.js';
import type { BillingPortalResponse } from '../models/BillingPortalResponse.js';
import type { BillingStatusResponse } from '../models/BillingStatusResponse.js';
import type { ChangeMemberRoleRequest } from '../models/ChangeMemberRoleRequest.js';
import type { ChangePlanRequest } from '../models/ChangePlanRequest.js';
import type { ControlApplicationStandardOperationRequest } from '../models/ControlApplicationStandardOperationRequest.js';
import type { CreateApplicationStandardLogDestinationRequest } from '../models/CreateApplicationStandardLogDestinationRequest.js';
import type { CreateApplicationStandardPublisherRequest } from '../models/CreateApplicationStandardPublisherRequest.js';
import type { CreateApplicationStandardVersionRequest } from '../models/CreateApplicationStandardVersionRequest.js';
import type { CreateAppRequest } from '../models/CreateAppRequest.js';
import type { CreateFinancialBudgetRequest } from '../models/CreateFinancialBudgetRequest.js';
import type { CreateOrgAPIKeyRequest } from '../models/CreateOrgAPIKeyRequest.js';
import type { CreateOrgRequest } from '../models/CreateOrgRequest.js';
import type { CreateReleaseFreezeRequest } from '../models/CreateReleaseFreezeRequest.js';
import type { DeleteFinancialBudgetRequest } from '../models/DeleteFinancialBudgetRequest.js';
import type { EgressOverageRequest } from '../models/EgressOverageRequest.js';
import type { EgressOverageResponse } from '../models/EgressOverageResponse.js';
import type { FinancialBudgetHistoryResponse } from '../models/FinancialBudgetHistoryResponse.js';
import type { FinancialBudgetListResponse } from '../models/FinancialBudgetListResponse.js';
import type { FinancialBudgetPreviewRequest } from '../models/FinancialBudgetPreviewRequest.js';
import type { FinancialBudgetPreviewResponse } from '../models/FinancialBudgetPreviewResponse.js';
import type { FinancialBudgetResponse } from '../models/FinancialBudgetResponse.js';
import type { FinancialCostsResponse } from '../models/FinancialCostsResponse.js';
import type { InvitationListResponse } from '../models/InvitationListResponse.js';
import type { InvitationWithTokenResponse } from '../models/InvitationWithTokenResponse.js';
import type { InviteMemberRequest } from '../models/InviteMemberRequest.js';
import type { InvoiceListResponse } from '../models/InvoiceListResponse.js';
import type { ListOrgActivityResponse } from '../models/ListOrgActivityResponse.js';
import type { ListOrgAPIKeysResponse } from '../models/ListOrgAPIKeysResponse.js';
import type { ListReleaseFreezesResponse } from '../models/ListReleaseFreezesResponse.js';
import type { MemberListResponse } from '../models/MemberListResponse.js';
import type { OrgAgentPolicyRequest } from '../models/OrgAgentPolicyRequest.js';
import type { OrgAgentPolicyResponse } from '../models/OrgAgentPolicyResponse.js';
import type { OrgAppListResponse } from '../models/OrgAppListResponse.js';
import type { OrgBillingEmailRequest } from '../models/OrgBillingEmailRequest.js';
import type { OrgBillingEmailResponse } from '../models/OrgBillingEmailResponse.js';
import type { OrgConvertRequest } from '../models/OrgConvertRequest.js';
import type { OrgConvertResponse } from '../models/OrgConvertResponse.js';
import type { OrgInvitationResponse } from '../models/OrgInvitationResponse.js';
import type { OrgListResponse } from '../models/OrgListResponse.js';
import type { OrgMemberResponse } from '../models/OrgMemberResponse.js';
import type { OrgMoveRequest } from '../models/OrgMoveRequest.js';
import type { OrgMoveResponse } from '../models/OrgMoveResponse.js';
import type { OrgPlanResponse } from '../models/OrgPlanResponse.js';
import type { OrgResponse } from '../models/OrgResponse.js';
import type { OrgSecurityPolicy } from '../models/OrgSecurityPolicy.js';
import type { PatchOrgRequest } from '../models/PatchOrgRequest.js';
import type { Preview } from '../models/Preview.js';
import type { PreviewList } from '../models/PreviewList.js';
import type { RaiseOverageCapRequest } from '../models/RaiseOverageCapRequest.js';
import type { ReleaseFreeze } from '../models/ReleaseFreeze.js';
import type { RevokeApplicationStandardExceptionRequest } from '../models/RevokeApplicationStandardExceptionRequest.js';
import type { RotateOrgAPIKeyRequest } from '../models/RotateOrgAPIKeyRequest.js';
import type { RotateOrgAPIKeyResponse } from '../models/RotateOrgAPIKeyResponse.js';
import type { SeatUsageResponse } from '../models/SeatUsageResponse.js';
import type { SetApplicationStandardLocalIntentRequest } from '../models/SetApplicationStandardLocalIntentRequest.js';
import type { TransferOwnershipRequest } from '../models/TransferOwnershipRequest.js';
import type { UpdateFinancialBudgetRequest } from '../models/UpdateFinancialBudgetRequest.js';
import type { UsageResponse } from '../models/UsageResponse.js';
import type { CancelablePromise } from '../core/CancelablePromise.js';
import { OpenAPI } from '../core/OpenAPI.js';
import { request as __request } from '../core/request.js';
export class OrgsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List a company organization's deploy freezes.
   * The organization's unlifted freezes that have not ended, on all of its apps and on single apps. Requires `org.read_app`. A personal organization's apps use `/v1/freezes` (409).
   * @returns ListReleaseFreezesResponse The organization's freezes.
   * @throws ApiError
   */
  public static listOrgReleaseFreezes({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<ListReleaseFreezesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/freezes',
      path: {
        'slug': slug,
      },
      errors: {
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
   * Freeze production releases of every app of a company organization.
   * Creates a freeze on all of the organization's apps; `app` must be empty (freeze one app with `POST /v1/apps/{slug}/freezes`). A member who deploys (`org.deploy_app`) may create a window; weekly and after-rollback policies need an owner or admin.
   * @returns ReleaseFreeze The freeze on all of the organization's apps.
   * @throws ApiError
   */
  public static createOrgReleaseFreeze({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: CreateReleaseFreezeRequest,
  }): CancelablePromise<ReleaseFreeze> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/freezes',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | env_var_invalid_key`,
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
   * Lift a company organization's deploy freeze.
   * Lifts one of the organization's freezes. Needs the admin scope (a signed-in session or an admin key). A member who deploys may lift a window they created; any other freeze needs an owner or admin. 404 `release_freeze_not_found` when the organization has no unlifted freeze with this ID.
   * @returns ReleaseFreeze The organization's lifted freeze.
   * @throws ApiError
   */
  public static liftOrgReleaseFreeze({
    slug,
    id,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * The ID of one of the organization's freezes.
     */
    id: string,
  }): CancelablePromise<ReleaseFreeze> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/freezes/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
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
   * Show whether agents may act in an organization.
   * An organization that never set a policy allows agents with every
   * capability. Every member may read it.
   *
   * @returns OrgAgentPolicyResponse The organization's agent policy.
   * @throws ApiError
   */
  public static getOrgAgentPolicy({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<OrgAgentPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/agent-policy',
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
   * Set whether agents may act in an organization.
   * Owners and admins only. Agents connecting to the organization get
   * only the capabilities the policy allows. Connections the new policy
   * no longer allows are revoked in the same request, and `revoked`
   * counts them.
   *
   * @returns OrgAgentPolicyResponse The policy as saved.
   * @throws ApiError
   */
  public static setOrgAgentPolicy({
    slug,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: OrgAgentPolicyRequest,
  }): CancelablePromise<OrgAgentPolicyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/agent-policy',
      path: {
        'slug': slug,
      },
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
   * List orgs the caller has an active membership in.
   * Returns the personal org + every shared org the caller
   * belongs to. Account-scoped (no `X-Active-Org` header needed).
   * The list is sorted by slug.
   *
   * @returns OrgListResponse The org list (may contain at most 1 personal + N shared).
   * @throws ApiError
   */
  public static listOrgs(): CancelablePromise<OrgListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs',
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
   * Create a shared org (caller becomes the first owner).
   * Mints a new shared (non-personal) org + the caller's owner
   * membership in one transaction. The slug must match
   * `^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$` (3..32 chars); name is
   * trimmed-non-empty (1..256 chars). Personal orgs cannot be
   * created via this endpoint — every account already has a
   * personal org (backfill). A new org starts on the Free plan,
   * and an account may own one Free org at a time.
   *
   * @returns OrgResponse The new shared org.
   * @throws ApiError
   */
  public static createOrg({
    requestBody,
    idempotencyKey,
  }: {
    requestBody: CreateOrgRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<OrgResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs',
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — the caller already owns as many Free orgs
        as an account may (\`org_free_limit_exceeded\`, with the limit
        and the observed count). Upgrade or delete one first.
        `,
        409: `\`409 Conflict\` — slug already taken (\`org_slug_taken\`) or the
        caller is already a member of an org with the same slug
        (\`org_already_member\`).
        `,
        422: `\`422 Unprocessable Entity\` — slug violates the \`OrgSlugPattern\`
        regex (lowercase alphanumeric + dashes, 3..32 chars).
        Stable code \`org_slug_invalid\`.
        `,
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
   * Get one org by slug.
   * Returns the org row + the caller's role on the org. Authz:
   * any active member of the org (`org.view`); non-members see
   * 403 `org_role_forbidden`. Unknown slugs are 404
   * `org_not_found` (IDOR-safe — the same wire shape as every org route).
   *
   * @returns OrgResponse The org + the caller's role.
   * @throws ApiError
   */
  public static getOrg({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<OrgResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is authenticated but lacks the
        \`org.view\` action on the target org. Stable code
        \`org_role_forbidden\`.
        `,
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
   * Update the org (name and/or plan).
   * Partial update; both fields are pointer-typed so the
   * handler distinguishes "omitted" from "clear". Authz
   * routing:
   * - `name` → `org.manage_billing` (owner + billing)
   * - `plan` → `org.change_plan` (owner only)
   * Personal orgs are immutable (`org_personal_immutable` 409).
   *
   * @returns OrgResponse The updated org.
   * @throws ApiError
   */
  public static updateOrg({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: PatchOrgRequest,
  }): CancelablePromise<OrgResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{slug}',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller lacks \`org.manage_billing\` (name)
        or \`org.change_plan\` (plan), OR the resulting member count
        would exceed the plan cap (\`OrgMembersMax\`).
        Stable codes \`org_role_forbidden\` | \`org_member_cap_exceeded\`.
        `,
        404: `code: not_found`,
        409: `\`409 Conflict\` — the target org is the caller's personal
        org (created by the backfill); personal orgs cannot be soft-deleted.
        immutable and cannot be modified by PATCH. Stable code
        \`org_personal_immutable\`.
        `,
        422: `\`422 Unprocessable Entity\` — slug violates the
        \`OrgSlugPattern\` regex (lowercase alphanumeric + dashes,
        3..32 chars). Stable code \`org_slug_invalid\`.
        `,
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
   * Soft-delete the org.
   * Marks the company organization as deleted_pending. Live managed
   * PostgreSQL databases must complete deletion first. Owner-only
   * (`org.delete`); personal organizations are immutable. Needs a
   * signed-in browser session with a fresh step-up; an API key cannot
   * delete an organization. Owners and admins are emailed.
   *
   * @returns void
   * @throws ApiError
   */
  public static deleteOrg({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is authenticated but lacks the
        \`org.delete\` action. Owner-only. Stable code
        \`org_role_forbidden\`. An API key gets
        \`browser_session_required\`; a stale sign-in gets
        \`step_up_required\`.
        `,
        404: `code: not_found`,
        409: `Personal organizations cannot be deleted (\`org_personal_immutable\`).
        A company with live managed PostgreSQL databases must delete them
        first (\`conflict\`).
        `,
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
   * List the organization's global infrastructure activity.
   * Returns one newest-first timeline across applications, deployments,
   * environment configuration, domains, certificates, and automated
   * platform actions. Every active member may read it (`org.view`).
   *
   * Entries are a curated customer-facing projection, not raw provider or
   * security audit payloads. Labels are captured at write time and `data`
   * contains non-secret display metadata only; environment values and
   * credentials are never included. Pass `next_before` back unchanged as
   * `before` to fetch the next older page.
   *
   * @returns ListOrgActivityResponse A stable keyset page of organization activity.
   * @throws ApiError
   */
  public static listOrgActivity({
    slug,
    before,
    limit = 50,
    kindPrefix,
    actorType,
    appId,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Opaque cursor returned as `next_before` by the prior page.
     */
    before?: string,
    /**
     * Maximum number of activity items to return in this page.
     */
    limit?: number,
    /**
     * Optional namespaced kind prefix, such as `deploy.`.
     */
    kindPrefix?: string,
    /**
     * Restrict results to one captured actor category.
     */
    actorType?: 'user' | 'api_key' | 'github' | 'system' | 'operator',
    /**
     * Restrict results to activity associated with this application.
     */
    appId?: string,
  }): CancelablePromise<ListOrgActivityResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/activity',
      path: {
        'slug': slug,
      },
      query: {
        'before': before,
        'limit': limit,
        'kind_prefix': kindPrefix,
        'actor_type': actorType,
        'app_id': appId,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Workspace app inventory requires the \`org.view\` action.`,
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
   * Page retained assignments and their current admission versions
   * Includes retained inactive assignments. The admission version governs new services; per-application adoption and persisted/observed progress are separate. Read a fresh revision before a reviewed update, deactivation or rollback. Read routes remain available while mutation admission is disabled. All organization roles require read scope and completed MFA.
   * @returns ApplicationStandardAssignmentList Organization-scoped assignment metadata with no credentials or private rollout proofs.
   * @throws ApiError
   */
  public static listApplicationStandardAssignments({
    slug,
    after,
    limit = 100,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Last assignment UUID from the previous page.
     */
    after?: string,
    /**
     * Maximum retained assignments to return in this page.
     */
    limit?: number,
  }): CancelablePromise<ApplicationStandardAssignmentList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-assignments',
      path: {
        'slug': slug,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller lacks read scope, current organization membership or completed MFA.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Assignment inventory storage is unavailable.`,
      },
    });
  }
  /**
   * Read a retained assignment and its current revision
   * Returns the retained assignment even when inactive. Its admission version governs new services; application adoption and consumer progress remain separate. Use its current revision to preview an update, deactivation or rollback. Available while mutations are disabled; requires organization membership, read scope and completed MFA.
   * @returns ApplicationStandardAssignment Retained assignment identity, admission version and revision for the selected organization.
   * @throws ApiError
   */
  public static getApplicationStandardAssignment({
    slug,
    assignment,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the retained assignment to inspect.
     */
    assignment: string,
  }): CancelablePromise<ApplicationStandardAssignment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-assignments/{assignment}',
      path: {
        'slug': slug,
        'assignment': assignment,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Assignment inspection requires read scope, current organization membership and completed MFA.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The selected assignment could not be read because storage is unavailable.`,
      },
    });
  }
  /**
   * Preview an assignment change without activating it
   * @returns ApplicationStandardReview Saved review preview; assignments and applications are unchanged.
   * @throws ApiError
   */
  public static previewApplicationStandardAssignment({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: ApplicationStandardReviewRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-reviews',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller lacks the required scope, organization action or completed MFA.`,
        404: `code: not_found`,
        409: `Assignment changed or inputs are busy; refresh and retry the preview.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Application standards storage is temporarily unavailable.`,
      },
    });
  }
  /**
   * Approve an exact saved review and queue a controlled rollout
   * Release gated and disabled by default. Requires a current organization owner or administrator, write scope and completed MFA. Approval rechecks the exact saved plan; operator controls compare the exact expected_updated_at from a current read. Installed settings and consumer observation remain separate. Aborting does not undo installed targets; rollback requires a fresh assignment preview and approval under current constraints.
   * @returns ApplicationStandardOperation Durable operation intent and retained target progress; consumer convergence is pending.
   * @throws ApiError
   */
  public static approveApplicationStandardReview({
    slug,
    review,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the saved review to approve with its exact hash.
     */
    review: string,
    requestBody: ApproveApplicationStandardReviewRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-reviews/{review}/approve',
      path: {
        'slug': slug,
        'review': review,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller lacks the required scope, current organization action or completed MFA.`,
        404: `code: not_found`,
        409: `Review changed or expired, inputs are busy, or the operation timestamp or state changed.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Application standards mutations are disabled or storage is unavailable.`,
      },
    });
  }
  /**
   * Pause outstanding targets in a controlled rollout
   * Pauses outstanding rollout targets without undoing installed settings. Requires the exact expected_updated_at from a current operation read, organization owner or administrator access, write scope and completed MFA. Release gated and disabled by default.
   * @returns ApplicationStandardOperation Paused operation with retained target progress and installed facts.
   * @throws ApiError
   */
  public static pauseApplicationStandardOperation({
    slug,
    operation,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the rollout operation to pause.
     */
    operation: string,
    requestBody: ControlApplicationStandardOperationRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-operations/{operation}/pause',
      path: {
        'slug': slug,
        'operation': operation,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The caller lacks the organization authorization, write scope or completed MFA required to pause this operation.`,
        404: `code: not_found`,
        409: `The operation timestamp or state changed; refresh before retrying pause.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The pause request cannot proceed while standards mutations are disabled or storage is unavailable.`,
      },
    });
  }
  /**
   * Resume a paused controlled rollout
   * Resumes an eligible paused operation using its exact current expected_updated_at. Requires organization owner or administrator access, write scope and completed MFA. Installed targets retain their progress; consumer observation continues separately. Release gated and disabled by default.
   * @returns ApplicationStandardOperation Resumed operation whose outstanding targets can continue their controlled rollout.
   * @throws ApiError
   */
  public static resumeApplicationStandardOperation({
    slug,
    operation,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the paused rollout operation to resume.
     */
    operation: string,
    requestBody: ControlApplicationStandardOperationRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-operations/{operation}/resume',
      path: {
        'slug': slug,
        'operation': operation,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The caller lacks the organization authorization, write scope or completed MFA required to resume this operation.`,
        404: `code: not_found`,
        409: `The operation timestamp or state changed; refresh before retrying resume.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The resume request cannot proceed while standards mutations are disabled or storage is unavailable.`,
      },
    });
  }
  /**
   * Abort outstanding targets while retaining installed facts
   * Aborts outstanding targets and retains already installed facts. Requires the exact expected_updated_at from a current operation read, organization owner or administrator access, write scope and completed MFA. Undoing installed settings requires a fresh rollback preview and approval. Release gated and disabled by default.
   * @returns ApplicationStandardOperation Aborted operation with outstanding targets stopped and installed facts retained.
   * @throws ApiError
   */
  public static abortApplicationStandardOperation({
    slug,
    operation,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the rollout operation to abort.
     */
    operation: string,
    requestBody: ControlApplicationStandardOperationRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-operations/{operation}/abort',
      path: {
        'slug': slug,
        'operation': operation,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The caller lacks the organization authorization, write scope or completed MFA required to abort this operation.`,
        404: `code: not_found`,
        409: `The operation timestamp or state changed; refresh before retrying abort.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `The abort request cannot proceed while standards mutations are disabled or storage is unavailable.`,
      },
    });
  }
  /**
   * Inspect a saved review, including expiry and blockers
   * @returns ApplicationStandardReview Saved review with its exact proposed changes, expiry and blockers.
   * @throws ApiError
   */
  public static getApplicationStandardReview({
    slug,
    review,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the saved review to inspect.
     */
    review: string,
  }): CancelablePromise<ApplicationStandardReview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-reviews/{review}',
      path: {
        'slug': slug,
        'review': review,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Saved review access requires the corresponding organization action, scope and completed MFA.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Saved review storage is temporarily unavailable.`,
      },
    });
  }
  /**
   * Inspect saved rollout targets and progress
   * @returns ApplicationStandardOperation Retained rollout operation and individual application target progress.
   * @throws ApiError
   */
  public static getApplicationStandardOperation({
    slug,
    operation,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the retained rollout operation to inspect.
     */
    operation: string,
  }): CancelablePromise<ApplicationStandardOperation> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-operations/{operation}',
      path: {
        'slug': slug,
        'operation': operation,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Rollout operation access requires the corresponding organization action, scope and completed MFA.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Rollout operation storage is temporarily unavailable.`,
      },
    });
  }
  /**
   * List approval, revocation and expiry history for a live application
   * UUID-ordered history with status evaluated at as_of. A full page has a next cursor; the final follow-up page may be empty. Historical approval does not imply that the exception contributes to current effective settings.
   * @returns ApplicationStandardExceptionList Exception approval and revocation history evaluated at the returned server timestamp.
   * @throws ApiError
   */
  public static listApplicationStandardExceptions({
    slug,
    app,
    after,
    limit = 100,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the live application enrolled in standards.
     */
    app: string,
    /**
     * Exclusive exception UUID from the preceding page.
     */
    after?: string,
    /**
     * Maximum records to return in this page.
     */
    limit?: number,
  }): CancelablePromise<ApplicationStandardExceptionList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions',
      path: {
        'slug': slug,
        'app': app,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Exception history access requires the corresponding organization action, scope and completed MFA.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Exception history storage is temporarily unavailable.`,
      },
    });
  }
  /**
   * Approve a bounded application exception
   * Requires an active owner or admin. Approves one field for an adopted immutable standard version; all independent constraints and platform controls still apply. The server enforces a future expiry within 30 days and queues a new desired revision.
   * Disabled by default until the application standards release acceptance gates pass.
   * Idempotency replay requires the current role and release gate. Saved intent is not consumer observation.
   *
   * @returns ApplicationStandardException Saved intent or retained exception approval; worker installation and consumer convergence remain separate.
   * @throws ApiError
   */
  public static approveApplicationStandardException({
    slug,
    app,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the live application enrolled in standards.
     */
    app: string,
    requestBody: ApproveApplicationStandardExceptionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardException> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions',
      path: {
        'slug': slug,
        'app': app,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller lacks the write scope, required organization action or completed MFA.`,
        404: `code: not_found`,
        409: `Exception history conflicts with the current enrollment revision, exception state or pending installation.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Exception history is disabled by the standards release gate or storage is unavailable. Disabled requests return application_standards_pending without changing intent.`,
      },
    });
  }
  /**
   * Read application standards intent, installed settings and observation progress.
   * Requires org.view_application_standards and a read-scoped credential, with MFA for sessions.
   * Local choices and desired revision describe saved intent. installed_effective describes
   * the last installed projection and is absent before installation. Neither persisted
   * settings nor this read establish consumer observation. Reads remain available while mutations are disabled.
   *
   * @returns ApplicationStandardEnrollment Scoped enrollment with saved adoption pins and installed field provenance.
   * @throws ApiError
   */
  public static getApplicationStandardEnrollment({
    slug,
    app,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of a live application belonging to this organization.
     */
    app: string,
  }): CancelablePromise<ApplicationStandardEnrollment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-enrollments/{app}',
      path: {
        'slug': slug,
        'app': app,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller lacks the read scope or organization action, or must complete MFA.`,
        404: `code: not_found`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Enrollment status storage is temporarily unavailable.`,
      },
    });
  }
  /**
   * Replace permitted local application settings
   * Requires an active owner, admin or developer. settings and additional_log_destinations replace the complete local intent; explicit empty values clear it. Mandatory settings and permitted extensions are checked atomically against the current desired revision. The response retains the last installed projection while a changed desired revision waits for installation.
   * Disabled by default until the application standards release acceptance gates pass.
   * Idempotency replay requires the current role and release gate. Saved intent is not consumer observation.
   *
   * @returns ApplicationStandardEnrollment Enrollment with replacement local intent, pending desired revision and the last installed projection.
   * @throws ApiError
   */
  public static setApplicationStandardLocalIntent({
    slug,
    app,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the enrolled application whose local settings will be replaced.
     */
    app: string,
    requestBody: SetApplicationStandardLocalIntentRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardEnrollment> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/application-standard-enrollments/{app}/local-intent',
      path: {
        'slug': slug,
        'app': app,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Updating local settings requires write scope, the enrollment mutation action and completed MFA.`,
        404: `code: not_found`,
        409: `Local enrollment intent conflicts with the current enrollment revision, exception state or pending installation.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Local enrollment intent is disabled by the standards release gate or storage is unavailable. Disabled requests return application_standards_pending without changing intent.`,
      },
    });
  }
  /**
   * Revoke an application exception and retain its approval history
   * Requires an active owner or admin and the current desired revision. The original approval, reason and value remain immutable; revocation queues reevaluation under the ordinary inherited controls. A conflicting local setting can leave the application blocked until it is corrected.
   * Disabled by default until the application standards release acceptance gates pass.
   * Idempotency replay requires the current role and release gate. Saved intent is not consumer observation.
   *
   * @returns ApplicationStandardException Retained exception approval with its revocation actor and timestamp; installation of inherited settings remains pending.
   * @throws ApiError
   */
  public static revokeApplicationStandardException({
    slug,
    app,
    exception,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UUID of the enrolled application whose exception will be revoked.
     */
    app: string,
    /**
     * UUID of the retained exception approval to revoke.
     */
    exception: string,
    requestBody: RevokeApplicationStandardExceptionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardException> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-enrollments/{app}/exceptions/{exception}/revoke',
      path: {
        'slug': slug,
        'app': app,
        'exception': exception,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Revoking an exception requires write scope, the organization exception action and completed MFA.`,
        404: `code: not_found`,
        409: `Exception revocation conflicts with the current enrollment revision, exception state or pending installation.`,
        429: `429 application/problem+json response. Authentication throttling uses
        \`auth_rate_limited\`; plan and usage limits use their specific stable
        codes such as \`plan_limit_concurrency\`, \`quota_exhausted\` and
        \`profile_investigation_limit\`. A full queue or backlog answers
        \`plan_queue_depth\`, \`plan_queue_backlog_bytes\` or
        \`plan_async_backlog\` with \`Retry-After\`: it drains as consumers work.
        `,
        503: `Exception revocation is disabled by the standards release gate or storage is unavailable. Disabled requests return application_standards_pending without changing intent.`,
      },
    });
  }
  /**
   * List the latest published application standard versions.
   * Requires org.view_application_standards. Publication does not activate a standard.
   * @returns ApplicationStandardList Latest versions, ordered by standard slug.
   * @throws ApiError
   */
  public static listApplicationStandards({
    slug,
    after,
    limit = 100,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Exclusive standard slug from next_page_after.
     */
    after?: string,
    /**
     * Maximum standard versions returned in this page.
     */
    limit?: number,
  }): CancelablePromise<ApplicationStandardList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standards',
      path: {
        'slug': slug,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot list standards in this organization.`,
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
   * Read an immutable application standard version.
   * Requires org.view_application_standards. Omitting version returns the latest published candidate.
   * @returns ApplicationStandardVersion Immutable version with canonical definition hash and publishing identity.
   * @throws ApiError
   */
  public static getApplicationStandardVersion({
    slug,
    standard,
    version,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Organization-local standard slug.
     */
    standard: string,
    /**
     * Immutable candidate version; omit to read the latest.
     */
    version?: number,
  }): CancelablePromise<ApplicationStandardVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standards/{standard}',
      path: {
        'slug': slug,
        'standard': standard,
      },
      query: {
        'version': version,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot inspect the requested standard version.`,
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
   * Publish a candidate application standard version.
   * Requires org.manage_application_standards (owner or admin), MFA and deploy-write scope.
   * expected_version is 0 for a new standard and the latest version for an update.
   * Publication creates immutable history and does not change an assignment or application.
   * A concurrent publication returns application_standard_version_stale without writes.
   *
   * @returns ApplicationStandardVersion Published candidate version.
   * @throws ApiError
   */
  public static publishApplicationStandardVersion({
    slug,
    standard,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Slug receiving the new immutable version.
     */
    standard: string,
    requestBody: CreateApplicationStandardVersionRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardVersion> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standards/{standard}/versions',
      path: {
        'slug': slug,
        'standard': standard,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot manage application standards in this organization.`,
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
   * List immutable organization-owned standard log-destinations.
   * Requires org.view_application_standards to list logging destination references.
   * @returns ApplicationStandardLogDestinationList Page of logging destination references ordered by ID.
   * @throws ApiError
   */
  public static listApplicationStandardLogDestinations({
    slug,
    after,
    limit = 100,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Exclusive logging destination ID from next_page_after.
     */
    after?: string,
    /**
     * Maximum logging destination references in this page.
     */
    limit?: number,
  }): CancelablePromise<ApplicationStandardLogDestinationList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-log-destinations',
      path: {
        'slug': slug,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot list logging destination references.`,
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
   * Create an immutable organization-owned logging destination.
   * Requires org.manage_application_standards to create logging destination references (owner or admin).
   * Existing resources cannot be edited. Rotation creates a new reference and
   * requires a new standard version to adopt it. Resource creation does not
   * enroll or change any service. Customer responses and audit events omit sealed credentials.
   *
   * @returns ApplicationStandardLogDestination Created immutable logging destination reference.
   * @throws ApiError
   */
  public static createApplicationStandardLogDestination({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: CreateApplicationStandardLogDestinationRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardLogDestination> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-log-destinations',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot create logging destination references in this organization.`,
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
   * Read an immutable logging destination reference.
   * Requires org.view_application_standards to read this logging destination in its owning organization.
   * @returns ApplicationStandardLogDestination Requested logging destination metadata.
   * @throws ApiError
   */
  public static getApplicationStandardLogDestination({
    slug,
    resource,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Immutable logging destination UUID.
     */
    resource: string,
  }): CancelablePromise<ApplicationStandardLogDestination> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-log-destinations/{resource}',
      path: {
        'slug': slug,
        'resource': resource,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot read this logging destination.`,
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
   * List immutable organization-owned standard publishers.
   * Requires org.view_application_standards to list publisher key references.
   * @returns ApplicationStandardPublisherList Page of publisher key references ordered by ID.
   * @throws ApiError
   */
  public static listApplicationStandardPublishers({
    slug,
    after,
    limit = 100,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Exclusive publisher key ID from next_page_after.
     */
    after?: string,
    /**
     * Maximum publisher key references in this page.
     */
    limit?: number,
  }): CancelablePromise<ApplicationStandardPublisherList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-publishers',
      path: {
        'slug': slug,
      },
      query: {
        'after': after,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot list publisher key references.`,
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
   * Create an immutable organization-owned publisher key.
   * Requires org.manage_application_standards to create publisher key references (owner or admin).
   * Existing resources cannot be edited. Rotation creates a new reference and
   * requires a new standard version to adopt it. Resource creation does not
   * enroll or change any service. Customer responses and audit events omit sealed credentials.
   *
   * @returns ApplicationStandardPublisher Created immutable publisher key reference.
   * @throws ApiError
   */
  public static createApplicationStandardPublisher({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: CreateApplicationStandardPublisherRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<ApplicationStandardPublisher> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/application-standard-publishers',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot create publisher key references in this organization.`,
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
   * Read an immutable publisher key reference.
   * Requires org.view_application_standards to read this publisher key in its owning organization.
   * @returns ApplicationStandardPublisher Requested publisher key metadata.
   * @throws ApiError
   */
  public static getApplicationStandardPublisher({
    slug,
    resource,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Immutable publisher key UUID.
     */
    resource: string,
  }): CancelablePromise<ApplicationStandardPublisher> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/application-standard-publishers/{resource}',
      path: {
        'slug': slug,
        'resource': resource,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller cannot read this publisher key.`,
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
   * List apps attributed to this workspace.
   * Returns a newest-first inventory of non-deleted apps whose persisted
   * `org_id` matches this workspace. Any active member with `org.view`
   * may read the minimal summary; creator identity and app configuration
   * are intentionally omitted while app-specific routes remain
   * creator-scoped.
   *
   * @returns OrgAppListResponse Safe summary of apps attributed to this workspace.
   * @throws ApiError
   */
  public static listOrgApps({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<OrgAppListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/apps',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `Caller is not an active member with \`org.view\`.`,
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
   * Create an app attributed to the organization.
   * Creates an app in this workspace and records the workspace id on the
   * app row, so app lifecycle activity is attributed to this organization.
   * The creator remains the account-level quota and billing identity in
   * this rollout slice; existing app-specific routes remain creator-scoped
   * until shared app access is migrated in follow-up work. Owners, admins,
   * and developers may create apps (`org.create_app`).
   *
   * @returns AppResponse The newly created organization-attributed app.
   * @throws ApiError
   */
  public static createOrgApp({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * App creation payload. See CreateAppRequest.
     */
    requestBody: CreateAppRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AppResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/apps',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Caller is not verified or lacks \`org.create_app\`.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `code: invalid_cpu_ram_pair — explicit ram_mb and vcpu do not match the canonical shape for the account plan.`,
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
   * List active members of the org.
   * Returns the active membership rows (the store returns
   * both active + removed; the handler filters at the API
   * boundary). Each row carries the joined `account.email`
   * so the dashboard can render `bob@acme.com` without a
   * second round-trip. Removed rows do NOT count toward the
   * member cap.
   *
   * @returns MemberListResponse The active member list.
   * @throws ApiError
   */
  public static listOrgMembers({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<MemberListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/members',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is authenticated but lacks the
        \`org.view\` action. Stable code \`org_role_forbidden\`.
        `,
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
   * Invite a new member (returns plaintext token ONCE).
   * Mints a 32-byte plaintext token, hashes it via SHA-256 for
   * storage, and returns the plaintext ONCE in the response.
   * The token expires after 14 days; admins can revoke earlier by
   * row ID via `DELETE /v1/orgs/{slug}/invitations/{invitation_id}` (owns
   * the accept surface too — see
   * `POST /v1/invitations/{token}/accept`). Role cannot be
   * `owner`; transfer-ownership is the only path to owner.
   *
   * @returns InvitationWithTokenResponse The invitation + the one-time plaintext token.
   * @throws ApiError
   */
  public static addOrgMember({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: InviteMemberRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<InvitationWithTokenResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/members',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller lacks \`org.invite_members\`, OR
        the resulting pending-invitation count would exceed the
        plan cap (\`OrgPendingInvitationsMax\`), OR the members and
        pending invitations already fill the plan's member seats.
        Stable codes \`org_role_forbidden\` | \`org_invitation_cap_exceeded\`.
        `,
        409: `\`409 Conflict\` — the target org is the caller's personal
        org (created by the backfill); personal orgs are immutable on POST /members (invite).
        immutable and cannot be modified by PATCH. Stable code
        \`org_personal_immutable\`. Also \`org_already_member\` when the
        email belongs to a member, and \`conflict\` when it already has a
        pending invitation.
        `,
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
   * List the platform previews the organization can join.
   * Like `GET /v1/previews`, for the organization: `joined` is the
   * company's opt-in, and `enabled` is decided for you acting under the
   * company. Previews released per account only are not listed. Requires
   * `org.view`.
   *
   * @returns PreviewList The previews the organization can join or already joined.
   * @throws ApiError
   */
  public static listOrgPreviews({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<PreviewList> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/previews',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`org_role_forbidden\`: you are not a member of the organization.`,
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
   * Join a platform preview for the organization.
   * Opts the organization in: every member gets the preview while acting
   * for the company, if their plan is eligible. Requires
   * `org.manage_previews` (owner or admin).
   *
   * @returns Preview The preview after the organization joined.
   * @throws ApiError
   */
  public static joinOrgPreview({
    slug,
    key,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Platform preview key, as GET /v1/previews lists it.
     */
    key: string,
  }): CancelablePromise<Preview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/previews/{key}',
      path: {
        'slug': slug,
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`org_role_forbidden\` or \`preview_plan_not_eligible\`.`,
        404: `\`preview_not_offered\`, or the organization does not exist.`,
        409: `\`preview_full\`, \`preview_org_unsupported\` (the preview is released per account only) or a concurrent change.`,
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
   * Leave a platform preview for the organization.
   * Removes the organization's opt-in. Requires `org.manage_previews` (owner or admin).
   * @returns Preview The preview after the organization left.
   * @throws ApiError
   */
  public static leaveOrgPreview({
    slug,
    key,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Platform preview key, as GET /v1/previews lists it.
     */
    key: string,
  }): CancelablePromise<Preview> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/previews/{key}',
      path: {
        'slug': slug,
        'key': key,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`org_role_forbidden\`: only an owner or admin can leave for the organization.`,
        404: `\`preview_not_offered\` (not a platform preview), or the organization does not exist.`,
        409: `\`preview_org_unsupported\`.`,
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
   * Change a member's role.
   * Owner-only (`org.change_role`). Role cannot be `owner` on
   * this endpoint; add an owner with `POST /v1/orgs/{slug}/owners`
   * or transfer ownership. Demoting an owner needs a signed-in
   * browser session (`browser_session_required` for an API key) and
   * step-up; demoting the last active owner surfaces as 409
   * `org_last_owner`.
   *
   * @returns OrgMemberResponse The updated member row.
   * @throws ApiError
   */
  public static updateOrgMemberRole({
    slug,
    userId,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Account UUID (the membership row's account_id). The
     * path segment is named `user_id` for backwards
     * compatibility with the dashboard's existing
     * /members/:user_id routes.
     *
     */
    userId: string,
    requestBody: ChangeMemberRoleRequest,
  }): CancelablePromise<OrgMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{slug}/members/{user_id}',
      path: {
        'slug': slug,
        'user_id': userId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is authenticated but lacks the
        \`org.change_role\` action. Owner-only. Stable code
        \`org_role_forbidden\`.
        `,
        404: `\`404 Not Found\` — caller is authenticated but the
        \`{user_id}\` path param does not correspond to any active
        member of the target org, OR the target org belongs to
        another tenant (IDOR-safe cross-tenant collapse).
        Stable code \`org_role_forbidden\`.
        `,
        409: `\`409 Conflict\` — caller attempted to demote the last
        active owner of the org. Stable code \`org_last_owner\`.
        `,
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
   * Remove a member.
   * Owner-only (`org.remove_members`). Stamps `removed_at` on
   * the row (the row stays for audit; live-cap count drops).
   * Self-removal is rejected at the boundary. Removing an owner
   * needs a signed-in browser session and step-up; removing the
   * last owner surfaces as 409 `org_last_owner`. The member whose email
   * the organization bills to cannot be removed while the organization
   * has a billing customer (409 `billing_contact_member`); set another
   * billing email with `PUT /v1/orgs/{slug}/billing/email` first.
   * If the billing-contact check cannot complete, returns retryable 503
   * without removing the member.
   *
   * @returns void
   * @throws ApiError
   */
  public static removeOrgMember({
    slug,
    userId,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Account UUID (the membership row's account_id). The
     * path segment is named `user_id` for backwards
     * compatibility with the dashboard's existing
     * /members/:user_id routes.
     *
     */
    userId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/members/{user_id}',
      path: {
        'slug': slug,
        'user_id': userId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is authenticated but lacks the
        \`org.remove_members\` action. Owner-only. Self-removal
        is refused at the boundary. Stable code
        \`org_role_forbidden\`.
        `,
        404: `\`404 Not Found\` — caller is authenticated but the
        target slug is unknown, OR \`{user_id}\` does not
        correspond to an active member, OR the org belongs
        to another tenant (IDOR-safe cross-tenant collapse).
        Stable codes \`org_role_forbidden\` | \`NotFound\`.
        `,
        409: `\`409 Conflict\` — caller attempted to remove (DELETE) the
        last active owner of the org. Stable code \`org_last_owner\`.
        `,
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
  /**
   * Leave an org.
   * Ends the caller's own membership. Any role may leave; the last
   * owner adds another owner or transfers ownership first
   * (`org_last_owner`). A personal org cannot be left,
   * and the org's billing contact must be replaced first
   * (`billing_contact_member`).
   *
   * @returns void
   * @throws ApiError
   */
  public static leaveOrg({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/leave',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `The caller is not an active member.`,
        409: `The caller is the owner (\`org_last_owner\`), the org is personal, or the caller is the billing contact.`,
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
   * Transfer ownership to another active member.
   * Atomically promotes `new_owner_account_id` to owner and
   * demotes the caller to admin via `Store.TransferOrgOwnership`
   * (a single PostgreSQL tx with `FOR UPDATE` locks on both
   * rows). To keep your own ownership, add an owner with
   * `POST /v1/orgs/{slug}/owners` instead. The new owner must already be an active
   * member of the org whose account is active. For a Free organization, the recipient must have
   * available Free-organization ownership capacity; admission is serialized
   * with organization creation and other incoming transfers. Needs a
   * signed-in browser session; an API key gets `browser_session_required`.
   *
   * @returns OrgResponse The org (post-transfer).
   * @throws ApiError
   */
  public static transferOrgOwnership({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: TransferOwnershipRequest,
  }): CancelablePromise<OrgResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/transfer_ownership',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is authenticated but is not the
        active owner of the target org (\`org_role_forbidden\`), or the
        recipient already owns the maximum number of Free organizations
        (\`org_free_limit_exceeded\`, with limit and observed count).
        `,
        404: `code: NotFound (new owner is not a member)`,
        409: `code: org_last_owner (caller not the active owner OR new owner already owner), or conflict (new owner's account is suspended or pending deletion)`,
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
   * Make an active member another owner.
   * Promotes `account_id` to owner. Owners are equal and nobody is
   * demoted; the last owner cannot step down, leave or be removed
   * (`org_last_owner`). Only an owner may call it, from a signed-in
   * browser session (an API key gets `browser_session_required`) with
   * step-up, or a recent sign-in for an account without two-factor.
   * The member's account must be active. For a Free organization the
   * member must have Free-organization ownership capacity. Every owner
   * and the new owner are emailed. Answers 404 where adding owners is
   * not available.
   *
   * @returns OrgMemberResponse The member, now an owner.
   * @throws ApiError
   */
  public static addOrgOwner({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: AddOrgOwnerRequest,
  }): CancelablePromise<OrgMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/owners',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — the caller is not an owner (\`org_role_forbidden\`),
        is not in a signed-in browser (\`browser_session_required\`), or the
        member already owns the maximum number of Free organizations
        (\`org_free_limit_exceeded\`, with limit and observed count).
        `,
        404: `code: not_found (the member is not an active member, or adding owners is not available)`,
        409: `code: conflict (the member is already an owner, or their account is suspended or pending deletion)`,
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
   * Convert an organization to your personal account.
   * Moves every project, with its apps, and every app outside a project
   * from `{slug}` into the caller's personal account in one step, then
   * deletes `{slug}`. Only an organization whose one active member is the
   * caller, an owner, converts. Databases, caches, domains, crons, queues,
   * buckets, alert rules, secrets and environment variables bound to the
   * apps move with them. The organization's API keys and pending
   * invitations are revoked; its subscription ends at the end of the
   * billing period and usage so far stays with it. The personal plan must
   * fit everything that moves. Needs a signed-in browser session with a
   * recent sign-in; an API key gets `browser_session_required`. With
   * `dry_run` nothing changes and the answer lists what would move.
   * Released per organization; while it is off the route answers 404.
   *
   * @returns OrgConvertResponse What moved into the personal account (or would, on a dry run).
   * @throws ApiError
   */
  public static convertOrgToPersonal({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody?: OrgConvertRequest,
  }): CancelablePromise<OrgConvertResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/convert',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The caller is not an owner of \`{slug}\`, the request did not come
        from a browser session, or the personal plan does not fit what
        would move (\`plan_limit_apps\`, \`plan_limit_ram\`,
        \`managed_postgres_quota_exceeded\` with limit and observed value).
        `,
        404: `code: not_found (no such organization, or converting is not available)`,
        409: `code: conflict (a personal organization, other members, or the detail lists what blocks the conversion: apps or projects another account created, databases or buckets bound to no app, or anything that blocks moving a project or app)`,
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
   * Move a project or a standalone app into this organization.
   * Moves a project with every app in it, or one app that is not in a
   * project, from `from_org` into `{slug}`, with the managed PostgreSQL
   * databases and caches bound only to those apps. The caller must be an owner
   * or admin of both organizations and needs a signed-in browser session
   * with a recent sign-in; an API key gets `browser_session_required`.
   * The target plan must fit the moved apps. Storage namespaces, secrets
   * and usage history keep their values: usage before the move stays
   * with `from_org`. A personal account only takes apps created under
   * it. Moving back is the undo: send the same request with the
   * organizations swapped. Released per organization; while it is off
   * the route answers 404.
   *
   * @returns OrgMoveResponse The committed move.
   * @throws ApiError
   */
  public static moveIntoOrg({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: OrgMoveRequest,
  }): CancelablePromise<OrgMoveResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/moves',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `The caller is not an owner or admin of \`{slug}\`, the request did
        not come from a browser session, or the target plan does not fit
        (\`plan_limit_apps\`, \`plan_limit_ram\`, \`managed_postgres_quota_exceeded\`
        with limit and observed value).
        `,
        404: `code: not_found (no such project, app or source organization the caller administers, or moves are not available)`,
        409: `code: conflict (already in that organization, the app is in a project, or the detail lists what blocks the move: a database or cache grant shared with an app that is not moving, a database restore pair split by the move, a running restore drill, a backup bucket that is not moving, bound domains, crons, queues, buckets or alert rules, open previews, a standard assigned by the current organization, a project slug the target already uses)`,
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
   * Read the organization's security policy.
   * Any member can read whether the organization requires two-factor
   * authentication.
   *
   * @returns OrgSecurityPolicy The organization's security policy.
   * @throws ApiError
   */
  public static getOrgSecurityPolicy({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<OrgSecurityPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/security-policy',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`org_mfa_required\` when the organization requires two-factor authentication and the caller has none.`,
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
   * Require or stop requiring two-factor authentication for members.
   * Owner-only (`org.manage_security`) and needs a fresh step-up. While
   * `require_mfa` is on, a member without two-factor authentication is
   * refused on the organization's routes with `org_mfa_required`, by
   * sessions and API keys alike, until they enrol. Turning it on needs
   * the caller to have two-factor authentication. Owners and admins
   * are emailed when the policy changes.
   *
   * @returns OrgSecurityPolicy The organization's security policy with the requested two-factor requirement applied.
   * @throws ApiError
   */
  public static putOrgSecurityPolicy({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: OrgSecurityPolicy,
  }): CancelablePromise<OrgSecurityPolicy> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/security-policy',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `\`org_role_forbidden\` for a non-owner; \`step_up_required\` for a stale sign-in.`,
        404: `code: not_found`,
        409: `\`conflict\` when the caller turning the requirement on has no two-factor authentication.`,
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
   * Peek at a pending invitation by token (no consumption).
   * Read-only lookup that returns the invitation metadata
   * (email, role, org slug, expires_at) without consuming the
   * token. Used by the dashboard to render "you've been invited
   * to Acme Inc. as developer" without forcing the invitee
   * to accept yet. added the accept surface at
   * `POST /v1/invitations/{token}/accept`.
   *
   * @returns OrgInvitationResponse The pending invitation.
   * @throws ApiError
   */
  public static peekInvitation({
    token,
  }: {
    /**
     * Plaintext or base64url-encoded invitation token. Tokens are
     * returned ONCE on the create call (`POST /v1/orgs/{slug}/members`)
     * and never re-served.
     *
     */
    token: string,
  }): CancelablePromise<OrgInvitationResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/invitations/{token}',
      path: {
        'token': token,
      },
      errors: {
        401: `code: unauthorized`,
        410: `code: org_invitation_invalid | org_invitation_expired | org_invitation_invalid (already consumed/revoked)`,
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
   * Accept an invitation token (consume + add as member).
   * Consumes the invitation via `Store.ConsumeOrgInvitation` —
   * the load-bearing tx stamps `consumed_at`, inserts the active
   * membership, and reads the live member cap (cap-in-tx
   * back-stop; documents). Two audit
   * rows fire post-mutation: `org.invitation.accepted`
   * (invitation-side record) and `org.member.added` (member-side
   * record). The bearer must have a valid session or API key but
   * no `X-Active-Org` — the invitation IS how they get one. adds step-up at accept time.
   *
   * @returns OrgMemberResponse The new membership row.
   * @throws ApiError
   */
  public static acceptInvitation({
    token,
    idempotencyKey,
  }: {
    /**
     * Plaintext or base64url-encoded invitation token (same
     * shape as the GET /v1/invitations/{token} parameter).
     *
     */
    token: string,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<OrgMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/invitations/{token}/accept',
      path: {
        'token': token,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — the org is at the member cap (stable code
        \`org_member_cap_exceeded\`), the caller has no fresh step-up
        (\`step_up_required\`), or the accepting account has not
        verified its email address (\`email_verification_required\`).
        The invitation's email match binds acceptance to the invitee
        only for a verified address. A live invitation made for another
        email answers \`org_invitation_email_mismatch\`, naming the masked
        invited email and the signed-in one.
        `,
        409: `\`409 Conflict\` — the bearer is already an active member
        of the target org. The wire detail carries the
        caller's current role. Stable code \`org_already_member\`.
        `,
        410: `\`410 Gone\` — the token is unknown, already consumed,
        already revoked, or expired. Stable codes
        \`org_invitation_invalid\` | \`org_invitation_expired\`.
        `,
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
   * Revoke a pending invitation.
   * Stamps `revoked_at` on a still-pending invitation via
   * `Store.RevokeOrgInvitation`. Owner + admin only
   * (`org.invite_members`, symmetric with the create-invite
   * path). Already-consumed / already-revoked / unknown IDs
   * collapse to a single `org_invitation_invalid` 410 (don't
   * leak which row state was reached). Emits
   * `org.invitation.revoked` with the stable invitation ID for dashboard
   * correlation. Plaintext tokens and hashes are never written to audit.
   *
   * @returns void
   * @throws ApiError
   */
  public static revokeInvitation({
    slug,
    invitationId,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Stable invitation row ID returned by organization invitation list
     * responses. The URL is org-scoped, so an ID from another organization
     * is treated as an invalid invitation.
     *
     */
    invitationId: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/invitations/{invitation_id}',
      path: {
        'slug': slug,
        'invitation_id': invitationId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller lacks \`org.invite_members\`.
        Stable code \`org_role_forbidden\`.
        `,
        404: `code: not_found`,
        410: `\`410 Gone\` — the ID is unknown, already consumed,
        or already revoked. Stable code \`org_invitation_invalid\`.
        `,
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
   * Seat usage visibility for the active org.
   * Returns `{used, limit, plan}` from `Store.CountActiveOrgMembers`
   * (the same row the cap-in-tx inside `ConsumeOrgInvitation`
   * reads). `limit` comes from `org.Plan.OrgMembersMax` — the
   * `free` plan returns `0` to render "personal org only" in the
   * dashboard rather than "0 of 0 used". Visibility-only; ships the per-seat pricing cut-over §"Out of
   * scope". Every role may read (gated by `org.view`).
   *
   * @returns SeatUsageResponse The seat usage.
   * @throws ApiError
   */
  public static getOrgSeatUsage({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<SeatUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/seat_usage',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller lacks \`org.view\`. Stable code
        \`org_role_forbidden\`.
        `,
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
   * List org invitations (every state).
   * Cursor-paginated list of every invitation minted on the
   * org — pending, consumed, revoked, expired — in
   * `created_at DESC` order (id tiebreak). The cursor is a
   * opaque (base64-url-of-JSON) compound key `(created_at,
   * id)`; `?before=<cursor>` partitions the next page so
   * the row at the boundary is visited exactly once even
   * under random UUIDs. Default limit
   * 25, max 100 (the strict-mode pagination contract).
   * Every role may read (gated by `org.view`,
   * the same access model as GET /v1/orgs/{slug}/members).
   * The dashboard renders it as a "Pending invitations" table
   * next to the "Members" table. Each successful render emits one
   * `org.invitation.viewed` audit row.
   *
   * @returns InvitationListResponse The page of invitations.
   * @throws ApiError
   */
  public static listOrgInvitations({
    slug,
    before,
    limit = 25,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Opaque cursor for the row immediately preceding the
     * next page. Base64-url encoding of a JSON object
     * `{"created_at":"...","id":"..."}` (the compound key,
     * encoded by the server in `next_before`). Pass the
     * prior response's `next_before` unchanged. Omit on
     * the first page. Malformed cursors return 400 with
     * the stable code `invalid_cursor`.
     *
     */
    before?: string,
    /**
     * Max invitations to return per page. Silently capped at 100.
     */
    limit?: number,
  }): CancelablePromise<InvitationListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/invitations',
      path: {
        'slug': slug,
      },
      query: {
        'before': before,
        'limit': limit,
      },
      errors: {
        400: `\`400 Bad Request\` — \`?limit=\` is malformed, < 1, or
        > 100. Stable code \`validation_failed\`.
        `,
        401: `code: unauthorized`,
        403: `\`403 Forbidden\` — caller is not a member of the
        active org. Stable code \`org_role_forbidden\`.
        `,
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
   * Get organization billing status.
   * Requires current organization membership and usage:read. Billing attachment belongs to the organization.
   * @returns BillingStatusResponse Organization billing attachment status.
   * @throws ApiError
   */
  public static getOrgBillingStatus({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<BillingStatusResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/billing/status',
      path: {
        'slug': slug,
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
   * Get organization monthly application usage.
   * Requires current organization membership and usage:read. Historical personal usage keeps its original billing subject.
   * @returns UsageResponse Monthly usage billed to this organization.
   * @throws ApiError
   */
  public static getOrgUsage({
    slug,
    month,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Billing month in YYYY-MM form (UTC). Defaults to the current month.
     */
    month?: string,
  }): CancelablePromise<Array<UsageResponse>> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/usage',
      path: {
        'slug': slug,
      },
      query: {
        'month': month,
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
   * List organization invoices.
   * Requires owner or billing role and usage:read. Returns invoices recorded under the organization billing subject.
   * @returns InvoiceListResponse One page of organization invoices, newest first.
   * @throws ApiError
   */
  public static listOrgInvoices({
    slug,
    month,
    before,
    limit = 25,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Optional billing month filter (UTC).
     */
    month?: string,
    /**
     * Cursor for the next older page.
     */
    before?: string,
    /**
     * Invoice page size.
     */
    limit?: number,
  }): CancelablePromise<InvoiceListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/invoices',
      path: {
        'slug': slug,
      },
      query: {
        'month': month,
        'before': before,
        'limit': limit,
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
   * Get the organization billing portal.
   * Requires the organization owner, admin credential scope, verified email, MFA and recent step-up. The provider session uses the organization customer identity.
   * @returns BillingPortalResponse Organization provider portal and payment method summary.
   * @throws ApiError
   */
  public static getOrgBillingPortal({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<BillingPortalResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/billing/portal',
      path: {
        'slug': slug,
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
   * Change the organization plan after provider confirmation.
   * Requires the organization owner, admin credential scope, verified email,
   * MFA and recent step-up. Paid entitlements activate only after provider
   * confirmation. Existing personal subscriptions are never reassigned.
   * A payment-required response carries checkout_url, or billing_portal_url
   * when the upgrade charge of an existing subscription is declined. The
   * first checkout bills the acting owner's email until
   * `PUT /v1/orgs/{slug}/billing/email` sets the organization's own.
   * Asking for the organization's current plan keeps its subscription,
   * undoing a scheduled cancellation or downgrade; while a cancellation is
   * scheduled any other plan answers 409 `billing_subscription_ending`.
   * A plan whose seats the active members exceed (the owner always keeps
   * one), or whose pending-invitation limit the pending invitations
   * exceed, answers 409 `conflict` naming how many to remove or revoke
   * first.
   *
   * @returns OrgPlanResponse The confirmed organization plan.
   * @throws ApiError
   */
  public static changeOrgPlan({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Target plan to submit to the organization billing provider.
     */
    requestBody: ChangePlanRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<OrgPlanResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/orgs/{slug}/plan',
      path: {
        'slug': slug,
      },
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
   * Read the organization's monthly spend cap.
   * Requires current organization membership and usage:read. Integer cents, zero when no overage is allowed, or null when no cap is set. An organization that owns its resources is billed, and capped, apart from its members.
   * @returns AccountOverageCapResponse The saved monthly spend cap.
   * @throws ApiError
   */
  public static getOrgOverageCap({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<AccountOverageCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/overage-cap',
      path: {
        'slug': slug,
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
   * Set or clear the organization's monthly spend cap.
   * Requires the organization owner, admin credential scope, verified email,
   * MFA and recent step-up. `{"overage_cap_cents": <int|null>}`: null clears
   * the cap, 0 allows no overage. Once the organization's overage this month
   * meets the cap, the scheduler stops its apps' wakes (HTTP 402
   * `admission_refused`) until the cap is raised or the month ends. A paid
   * organization starts with its plan's default cap.
   *
   * @returns AccountOverageCapResponse The organization's spend cap after the change.
   * @throws ApiError
   */
  public static setOrgOverageCap({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: RaiseOverageCapRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<AccountOverageCapResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/overage-cap',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
   * Read the organization's egress overage election.
   * Requires current organization membership and usage:read. An organization that owns its resources elects egress overage apart from its members.
   * @returns EgressOverageResponse The organization's election.
   * @throws ApiError
   */
  public static getOrgEgressOverage({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<EgressOverageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/egress-overage',
      path: {
        'slug': slug,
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
   * Turn the organization's egress overage election on or off.
   * Requires the organization owner, admin credential scope, verified email,
   * MFA and recent step-up. `{"enabled": true|false}`; turning it on needs a
   * paid plan (HTTP 402 `plan_egress_overage_not_allowed`).
   *
   * @returns EgressOverageResponse The organization's election after the change.
   * @throws ApiError
   */
  public static setOrgEgressOverage({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: EgressOverageRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<EgressOverageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/egress-overage',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        402: `code: plan_egress_overage_not_allowed — the organization's plan stops at its egress allowance; move the organization to a paid plan.`,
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
   * Read the organization's attributable usage costs.
   * Requires current organization membership, usage:read and session MFA.
   * An organization that owns its resources pays for its apps, so their
   * usage evidence is recorded under it rather than under the members who
   * created them. Same report as GET /v1/billing/costs, for the organization.
   *
   * @returns FinancialCostsResponse Organization-owned cost breakdown, coverage, forecasts, and separate invoice facts.
   * @throws ApiError
   */
  public static getOrgFinancialCosts({
    slug,
    month,
    by,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * UTC usage month of the organization's report; defaults to the current month.
     */
    month?: string,
    /**
     * Also group the organization's usage: `project`, `creator` (the member who created each app) or `deployer` (the member who made the deployment that ran). `creator` and `deployer` need an owner, admin or billing member.
     */
    by?: 'project' | 'creator' | 'deployer',
  }): CancelablePromise<FinancialCostsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/billing/costs',
      path: {
        'slug': slug,
      },
      query: {
        'month': month,
        'by': by,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * List the organization's budget policies.
   * Requires current organization membership, usage:read and session MFA. Deleted policies are omitted. Drafts do not enforce limits.
   * @returns FinancialBudgetListResponse Organization-owned policies, bounded to 128.
   * @throws ApiError
   */
  public static listOrgFinancialBudgets({
    slug,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
  }): CancelablePromise<FinancialBudgetListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/billing/budgets',
      path: {
        'slug': slug,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Save an organization budget policy.
   * Requires the organization owner or billing role, admin scope, session MFA
   * and an Idempotency-Key (1..255 bytes). A budget covers what the
   * organization pays for: its apps, projects and environments, and its
   * whole account scope. The organization must own its resources. Monitored
   * notify and compute-only stop_previews policies can activate; alerts go
   * to the organization's billing contact. Strict policies return 422
   * financial_budget_activation_unavailable.
   *
   * @returns FinancialBudgetResponse Saved policy with revision 1; retries retain its identity.
   * @throws ApiError
   */
  public static createOrgFinancialBudget({
    slug,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Stable identity of this organization budget creation, required for retries.
     */
    idempotencyKey: string,
    requestBody: CreateFinancialBudgetRequest,
  }): CancelablePromise<FinancialBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/billing/budgets',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Invalid organization policy count, or a strict or unsupported activation; nothing was written.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Preview an organization budget and its workload consequences without writes.
   * Requires current organization membership, usage:read and session MFA. Same preview as POST /v1/billing/budgets/preview, over the apps the organization pays for. No policies, holds or decisions are written.
   * @returns FinancialBudgetPreviewResponse The organization's financial observation, affected workloads and readiness.
   * @throws ApiError
   */
  public static previewOrgFinancialBudget({
    slug,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: FinancialBudgetPreviewRequest,
  }): CancelablePromise<FinancialBudgetPreviewResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/orgs/{slug}/billing/budgets/preview',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        422: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Read an organization budget, including its deletion tombstone.
   * Requires current organization membership, usage:read and session MFA. Foreign or missing policies return 404.
   * @returns FinancialBudgetResponse The organization budget's saved intent and enforcement readiness.
   * @throws ApiError
   */
  public static getOrgFinancialBudget({
    slug,
    id,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Stable identity of an organization-owned budget policy.
     */
    id: string,
  }): CancelablePromise<FinancialBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/billing/budgets/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Replace an organization budget at its expected revision.
   * Requires the organization owner or billing role, admin scope, session MFA and Idempotency-Key. expected_revision must match the current policy; stale edits return 409. Strict policies return 422 financial_budget_activation_unavailable.
   * @returns FinancialBudgetResponse Updated policy and incremented revision.
   * @throws ApiError
   */
  public static updateOrgFinancialBudget({
    slug,
    id,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Stable identity of an organization-owned budget policy.
     */
    id: string,
    /**
     * Retry key for replacing this organization budget at its expected revision.
     */
    idempotencyKey: string,
    requestBody: UpdateFinancialBudgetRequest,
  }): CancelablePromise<FinancialBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/billing/budgets/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        422: `Strict or unsupported activation for an organization; its current revision is kept.`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Tombstone an organization budget while retaining its revision history.
   * Requires the organization owner or billing role, admin scope, session MFA and Idempotency-Key. expected_revision prevents stale deletion.
   * @returns FinancialBudgetResponse The organization budget's tombstone at its next revision.
   * @throws ApiError
   */
  public static deleteOrgFinancialBudget({
    slug,
    id,
    idempotencyKey,
    requestBody,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Stable identity of an organization-owned budget policy.
     */
    id: string,
    /**
     * Retry identity for tombstoning this organization budget.
     */
    idempotencyKey: string,
    requestBody: DeleteFinancialBudgetRequest,
  }): CancelablePromise<FinancialBudgetResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/orgs/{slug}/billing/budgets/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        409: `code: conflict`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Page through an organization budget's immutable revisions.
   * Requires current organization membership, usage:read and session MFA. Use next_revision as after_revision for continuation.
   * @returns FinancialBudgetHistoryResponse The organization budget's revisions, oldest first.
   * @throws ApiError
   */
  public static listOrgFinancialBudgetRevisions({
    slug,
    id,
    afterRevision,
    limit = 100,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    /**
     * Organization budget whose immutable revision audit is listed.
     */
    id: string,
    /**
     * Exclusive cursor over the organization budget's revisions; pass the last next_revision.
     */
    afterRevision?: number,
    /**
     * Maximum organization budget revisions returned in this page.
     */
    limit?: number,
  }): CancelablePromise<FinancialBudgetHistoryResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/orgs/{slug}/billing/budgets/{id}/revisions',
      path: {
        'slug': slug,
        'id': id,
      },
      query: {
        'after_revision': afterRevision,
        'limit': limit,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
        404: `code: not_found`,
        503: `Generic 503 envelope. Used by the API capacity gate (e.g.
        host age recipient not loaded → registry credential PUT
        returns 503 instead of accepting plaintext).
        `,
      },
    });
  }
  /**
   * Set the email the organization bills to.
   * Requires the organization owner, admin credential scope, verified email,
   * MFA and recent step-up. The billing provider sends this address the
   * organization's invoices and signs it in to the organization's billing
   * portal, so use an address the organization controls rather than a
   * member's. The first organization checkout bills the member who starts
   * it until this is set. When the organization already has a billing
   * customer, the customer moves to the new email first and nothing changes
   * if the provider refuses. The provider keeps one customer per email: an
   * email another Gregale account or organization already pays with is
   * refused with 409 `billing_email_in_use`. While a member's email is the
   * billing email, that member cannot be removed (409
   * `billing_contact_member`).
   *
   * @returns OrgBillingEmailResponse The organization's billing email after the change.
   * @throws ApiError
   */
  public static setOrgBillingEmail({
    slug,
    requestBody,
    idempotencyKey,
  }: {
    /**
     * Org slug. Lowercase letters, digits, hyphens; must start
     * and end with alnum. 3..32 chars. Mirrors `OrgSlugPattern` exactly so the spec drift gate
     * (`make spec-check`) stays green.
     *
     */
    slug: string,
    requestBody: OrgBillingEmailRequest,
    /**
     * Idempotency key for the POST. Stored for 24h. On replay the server
     * returns the original response with `Idempotent-Replayed: true`.
     *
     */
    idempotencyKey?: string,
  }): CancelablePromise<OrgBillingEmailResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/orgs/{slug}/billing/email',
      path: {
        'slug': slug,
      },
      headers: {
        'Idempotency-Key': idempotencyKey,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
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
        502: `The billing provider could not move the customer (\`billing_email_change_failed\`); the billing email is unchanged.`,
      },
    });
  }
}
