/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerListResponse } from '../models/APIConsumerListResponse.js';
import type { APIConsumerResponse } from '../models/APIConsumerResponse.js';
import type { ConsumerCredentialField } from '../models/ConsumerCredentialField.js';
import type { ConsumerCredentialFieldsResponse } from '../models/ConsumerCredentialFieldsResponse.js';
import type { ConsumerCredentialsResponse } from '../models/ConsumerCredentialsResponse.js';
import type { ConsumerIdentityListResponse } from '../models/ConsumerIdentityListResponse.js';
import type { ConsumerKeyListResponse } from '../models/ConsumerKeyListResponse.js';
import type { ConsumerKeyResponse } from '../models/ConsumerKeyResponse.js';
import type { ConsumerTeamMember } from '../models/ConsumerTeamMember.js';
import type { ConsumerTeamResponse } from '../models/ConsumerTeamResponse.js';
import type { ConsumerTeamUsageResponse } from '../models/ConsumerTeamUsageResponse.js';
import type { CreateAPIConsumerRequest } from '../models/CreateAPIConsumerRequest.js';
import type { CreateConsumerKeyRequest } from '../models/CreateConsumerKeyRequest.js';
import type { InviteConsumerTeamMemberRequest } from '../models/InviteConsumerTeamMemberRequest.js';
import type { InviteConsumerTeamMemberResponse } from '../models/InviteConsumerTeamMemberResponse.js';
import type { PutConsumerCredentialFieldRequest } from '../models/PutConsumerCredentialFieldRequest.js';
import type { PutConsumerCredentialRequest } from '../models/PutConsumerCredentialRequest.js';
import type { RemoveConsumerTeamMemberResponse } from '../models/RemoveConsumerTeamMemberResponse.js';
import type { TransferConsumerTeamRequest } from '../models/TransferConsumerTeamRequest.js';
import type { UpdateConsumerTeamMemberRequest } from '../models/UpdateConsumerTeamMemberRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class ConsumersService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List which upstream credentials you have set, with your consumer key.
   * For an app's customers. Values are never returned. setup_url is a
   * short-lived signed link to the hosted page where the credentials can
   * be set in a browser.
   *
   * @returns ConsumerCredentialsResponse Your credential fields, whether each is set, and a hosted page link.
   * @throws ApiError
   */
  public static listConsumerCredentials({
    slug,
  }: {
    /**
     * The app whose credentials your consumer key reads.
     */
    slug: string,
  }): CancelablePromise<ConsumerCredentialsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-credentials/{slug}',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `Too many credential reads with this consumer key (\`consumer_credentials_rate_limited\`).`,
      },
    });
  }
  /**
   * Set one of your upstream credentials, with your consumer key.
   * The value is sealed at rest and sent to the app only on your own
   * requests. It applies to your next request.
   *
   * @returns void
   * @throws ApiError
   */
  public static putConsumerCredential({
    slug,
    name,
    requestBody,
  }: {
    /**
     * The app whose credential your consumer key changes.
     */
    slug: string,
    /**
     * The credential field to set or remove.
     */
    name: string,
    requestBody: PutConsumerCredentialRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/consumer-credentials/{slug}/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        422: `The value is empty, too long or fails the field's pattern, or the field is unknown (\`consumer_credential_invalid\`).`,
        429: `Too many credential writes with this consumer key (\`consumer_credentials_rate_limited\`).`,
        503: `Credential sealing is not configured on this platform (\`consumer_credentials_unavailable\`).`,
      },
    });
  }
  /**
   * Remove one of your upstream credentials, with your consumer key.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerCredential({
    slug,
    name,
  }: {
    /**
     * The app whose credential your consumer key changes.
     */
    slug: string,
    /**
     * The credential field to set or remove.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/consumer-credentials/{slug}/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
        429: `Too many credential removals with this consumer key (\`consumer_credentials_rate_limited\`).`,
      },
    });
  }
  /**
   * List your team's members and seats, with your consumer key.
   * For an app's customers. A key issued before
   * teams belongs to the owner. Owner and admins also get page_url, a
   * one-hour signed link to the hosted team page.
   *
   * @returns ConsumerTeamResponse The team.
   * @throws ApiError
   */
  public static listConsumerTeamMembers({
    slug,
    all,
  }: {
    /**
     * The app whose team members your consumer key lists or invites to.
     */
    slug: string,
    /**
     * true lists removed members too.
     */
    all?: boolean,
  }): CancelablePromise<ConsumerTeamResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-team/{slug}/members',
      path: {
        'slug': slug,
      },
      query: {
        'all': all,
      },
      errors: {
        401: `code: unauthorized`,
        429: `Too many team calls with this consumer key (\`consumer_team_rate_limited\`).`,
      },
    });
  }
  /**
   * Invite an address to your team, with your consumer key.
   * Owner and admins only. Active members and unexpired invites count
   * against the plan's seats. The join URL is returned only here; the
   * invite expires after 7 days.
   *
   * @returns InviteConsumerTeamMemberResponse The invite and its join URL.
   * @throws ApiError
   */
  public static inviteConsumerTeamMember({
    slug,
    requestBody,
  }: {
    /**
     * The app whose team members your consumer key lists or invites to.
     */
    slug: string,
    requestBody: InviteConsumerTeamMemberRequest,
  }): CancelablePromise<InviteConsumerTeamMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-team/{slug}/members',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Your role cannot invite (\`consumer_team_forbidden\`), or the API takes no new members (\`consumer_teams_not_released\`).`,
        409: `Every seat is taken (\`consumer_team_member_cap\`, with limit and observed), or the address is already on the team.`,
        429: `More than 20 invites this hour (\`consumer_team_invite_rate_limited\`) or too many calls (\`consumer_team_rate_limited\`).`,
      },
    });
  }
  /**
   * Change a member's role or monthly unit cap, with your consumer key.
   * Owner and admins only. The owner changes only by transfer.
   * @returns ConsumerTeamMember The member.
   * @throws ApiError
   */
  public static updateConsumerTeamMember({
    slug,
    memberId,
    requestBody,
  }: {
    /**
     * The app whose team member your consumer key changes or removes.
     */
    slug: string,
    /**
     * The member to change or remove.
     */
    memberId: string,
    requestBody: UpdateConsumerTeamMemberRequest,
  }): CancelablePromise<ConsumerTeamMember> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/consumer-team/{slug}/members/{member_id}',
      path: {
        'slug': slug,
        'member_id': memberId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Your role cannot change members, or the target is the owner (\`consumer_team_forbidden\`).`,
        404: `code: not_found`,
        409: `The member was removed.`,
      },
    });
  }
  /**
   * Remove a member or cancel an invite, with your consumer key.
   * Owner and admins remove anyone but the owner; a member may remove
   * themselves. The member's keys are revoked in the same step.
   *
   * @returns RemoveConsumerTeamMemberResponse The removed member and how many keys were revoked.
   * @throws ApiError
   */
  public static removeConsumerTeamMember({
    slug,
    memberId,
  }: {
    /**
     * The app whose team member your consumer key changes or removes.
     */
    slug: string,
    /**
     * The member to change or remove.
     */
    memberId: string,
  }): CancelablePromise<RemoveConsumerTeamMemberResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/consumer-team/{slug}/members/{member_id}',
      path: {
        'slug': slug,
        'member_id': memberId,
      },
      errors: {
        401: `code: unauthorized`,
        403: `Your role cannot remove this member (\`consumer_team_forbidden\`).`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Make another active member the owner, with your consumer key.
   * Owner only. The old owner becomes an admin.
   * @returns void
   * @throws ApiError
   */
  public static transferConsumerTeam({
    slug,
    requestBody,
  }: {
    /**
     * The app whose team ownership your consumer key transfers.
     */
    slug: string,
    requestBody: TransferConsumerTeamRequest,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/consumer-team/{slug}/transfer',
      path: {
        'slug': slug,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Only the owner transfers (\`consumer_team_forbidden\`).`,
        404: `code: not_found`,
        409: `The member is not active.`,
      },
    });
  }
  /**
   * Read each member's share of the team's usage, with your consumer key.
   * Sums whole UTC months, the current one included. Owner and admins
   * see every member; a member sees only their own row.
   *
   * @returns ConsumerTeamUsageResponse Per-member usage.
   * @throws ApiError
   */
  public static getConsumerTeamUsage({
    slug,
    months,
  }: {
    /**
     * The app whose team usage your consumer key reads.
     */
    slug: string,
    /**
     * Months to sum, 1 (default) to 12.
     */
    months?: number,
  }): CancelablePromise<ConsumerTeamUsageResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/consumer-team/{slug}/usage',
      path: {
        'slug': slug,
      },
      query: {
        'months': months,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * List stable API consumer identities for an app.
   * @returns APIConsumerListResponse Consumer identities (never includes credentials).
   * @throws ApiError
   */
  public static listApiConsumers({
    slug,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Project environment slug. Omitted or production lists production's consumers; a stage's consumers are its own.
     */
    environment?: string,
  }): CancelablePromise<APIConsumerListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Register a stable API consumer identity.
   * With `environment` set to a stage, the consumer and its keys belong
   * to that stage: the stage's hosts accept only its own consumers once it
   * has any, and production's until then. Plan assignments follow the
   * consumer; trials and billing apply to production consumers only. A
   * stage consumer may reuse a production `external_ref` and key names.
   * Creating a stage's consumer answers 501 `not_implemented` until the
   * platform enables it.
   *
   * @returns APIConsumerResponse The created consumer identity.
   * @throws ApiError
   */
  public static createApiConsumer({
    slug,
    requestBody,
    environment,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    requestBody: CreateAPIConsumerRequest,
    /**
     * Project environment slug. Omitted or production creates a production consumer.
     */
    environment?: string,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers',
      path: {
        'slug': slug,
      },
      query: {
        'environment': environment,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Fetch one API consumer identity.
   * @returns APIConsumerResponse The consumer identity.
   * @throws ApiError
   */
  public static getApiConsumer({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Target API consumer identity UUID.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Revoke an API consumer identity.
   * @returns APIConsumerResponse The revoked consumer identity.
   * @throws ApiError
   */
  public static revokeApiConsumer({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * Target API consumer identity UUID.
     */
    consumerId: string,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the upstream credentials the app's consumers supply.
   * @returns ConsumerCredentialFieldsResponse The app's credential fields with how many consumers set each.
   * @throws ApiError
   */
  public static listConsumerCredentialFields({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerCredentialFieldsResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-credential-fields',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Declare or change an upstream credential the app's consumers supply.
   * Each consumer sets their own value. The gateway sends it on that
   * consumer's requests only (header delivery) or the app reads it with
   * the request's ticket (fetch delivery). A required field the consumer
   * has not set is refused before the app wakes.
   *
   * @returns ConsumerCredentialField The stored credential field.
   * @throws ApiError
   */
  public static putConsumerCredentialField({
    slug,
    name,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The credential field to declare, change or remove.
     */
    name: string,
    requestBody: PutConsumerCredentialFieldRequest,
  }): CancelablePromise<ConsumerCredentialField> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PUT',
      url: '/v1/apps/{slug}/consumer-credential-fields/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
        403: `Consumer credentials are not released to this account (\`capability_not_released\`).`,
        404: `code: not_found`,
        422: `An invalid name, label, URL or pattern, or the app already has the most fields (\`consumer_credential_field_limit_exceeded\`, limit 8).`,
      },
    });
  }
  /**
   * Remove a credential field and every consumer's value for it.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerCredentialField({
    slug,
    name,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The credential field to declare, change or remove.
     */
    name: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumer-credential-fields/{name}',
      path: {
        'slug': slug,
        'name': name,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List the OAuth sign-ins of the app's MCP server and the consumers they bill to, newest first.
   * @returns ConsumerIdentityListResponse The app's consumer identities.
   * @throws ApiError
   */
  public static listConsumerIdentities({
    slug,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
  }): CancelablePromise<ConsumerIdentityListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumer-identities',
      path: {
        'slug': slug,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Unlink an OAuth sign-in from its consumer; the next sign-in enrolls again or links by key.
   * @returns void
   * @throws ApiError
   */
  public static deleteConsumerIdentity({
    slug,
    id,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * The identity to unlink, as listed by the consumer identities endpoint.
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumer-identities/{id}',
      path: {
        'slug': slug,
        'id': id,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * List credentials for an API consumer (secret omitted).
   * @returns ConsumerKeyListResponse Consumer keys without plaintext secrets.
   * @throws ApiError
   */
  public static listConsumerKeys({
    slug,
    consumerId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API consumer identity UUID owning these credentials.
     */
    consumerId: string,
  }): CancelablePromise<ConsumerKeyListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/keys',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
  /**
   * Issue a new consumer credential. Plaintext is returned once.
   * @returns ConsumerKeyResponse The created credential; key is returned exactly once.
   * @throws ApiError
   */
  public static createConsumerKey({
    slug,
    consumerId,
    requestBody,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API consumer identity UUID owning these credentials.
     */
    consumerId: string,
    requestBody: CreateConsumerKeyRequest,
  }): CancelablePromise<ConsumerKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/keys',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `code: unauthorized`,
        402: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
        403: `code: plan_limit_apps | plan_limit_ram | plan_limit_concurrency | plan_min_instances_not_allowed | plan_limit_secrets | plan_cron_quota | app_layer_too_large | image_egress_denied`,
      },
    });
  }
  /**
   * Revoke a consumer credential.
   * @returns ConsumerKeyResponse The revoked credential (secret omitted).
   * @throws ApiError
   */
  public static revokeConsumerKey({
    slug,
    consumerId,
    keyId,
  }: {
    /**
     * App slug. Lowercase letters, digits, hyphens; must start and end with alnum.
     */
    slug: string,
    /**
     * API consumer identity UUID for the key being revoked.
     */
    consumerId: string,
    /**
     * Consumer credential UUID.
     */
    keyId: string,
  }): CancelablePromise<ConsumerKeyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/apps/{slug}/consumers/{consumer_id}/keys/{key_id}',
      path: {
        'slug': slug,
        'consumer_id': consumerId,
        'key_id': keyId,
      },
      errors: {
        401: `code: unauthorized`,
        404: `code: not_found`,
      },
    });
  }
}
