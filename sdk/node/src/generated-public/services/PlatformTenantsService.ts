/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { APIConsumerResponse } from '../models/APIConsumerResponse.js';
import type { CreatePlatformTenantRequest } from '../models/CreatePlatformTenantRequest.js';
import type { LinkPlatformTenantConsumerRequest } from '../models/LinkPlatformTenantConsumerRequest.js';
import type { PlatformTenantDetailResponse } from '../models/PlatformTenantDetailResponse.js';
import type { PlatformTenantListResponse } from '../models/PlatformTenantListResponse.js';
import type { PlatformTenantResponse } from '../models/PlatformTenantResponse.js';
import type { SetPlatformTenantStatusRequest } from '../models/SetPlatformTenantStatusRequest.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class PlatformTenantsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * List account-level platform customers.
   * @returns PlatformTenantListResponse One page of platform customers.
   * @throws ApiError
   */
  public static listPlatformTenants({
    limit = 100,
    offset,
    pageToken,
  }: {
    /**
     * Maximum number of platform tenants in this page.
     */
    limit?: number,
    /**
     * Zero-based offset for the account's tenant list.
     */
    offset?: number,
    /**
     * Opaque cursor returned as next_page_token. Cannot be combined with offset; use it for stable traversal while tenants are being created.
     */
    pageToken?: string,
  }): CancelablePromise<PlatformTenantListResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants',
      query: {
        'limit': limit,
        'offset': offset,
        'page_token': pageToken,
      },
      errors: {
        400: `code: validation_failed | source_invalid | build_undetected | handler_missing | image_required | cron_invalid | secret_invalid_key`,
        401: `code: unauthorized`,
      },
    });
  }
  /**
   * Register an account-level end customer idempotently by external_ref.
   * @returns PlatformTenantResponse Existing customer with the same external_ref and name.
   * @throws ApiError
   */
  public static createPlatformTenant({
    requestBody,
  }: {
    requestBody: CreatePlatformTenantRequest,
  }): CancelablePromise<PlatformTenantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        409: `code: conflict`,
      },
    });
  }
  /**
   * Read one customer and its linked app consumers and tenant surfaces.
   * @returns PlatformTenantDetailResponse Customer with current resource links.
   * @throws ApiError
   */
  public static getPlatformTenant({
    id,
  }: {
    /**
     * Platform tenant UUID in the authenticated account.
     */
    id: string,
  }): CancelablePromise<PlatformTenantDetailResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/account/platform-tenants/{id}',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Suspend or resume linked consumer credentials and hostnames.
   * Anonymous traffic, independent JWT auth, and unrelated app domains keep their own access policy.
   * @returns PlatformTenantResponse Updated platform customer.
   * @throws ApiError
   */
  public static setPlatformTenantStatus({
    id,
    requestBody,
  }: {
    /**
     * Platform tenant UUID in the authenticated account.
     */
    id: string,
    requestBody: SetPlatformTenantStatusRequest,
  }): CancelablePromise<PlatformTenantResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/account/platform-tenants/{id}',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Link an existing same-account app consumer to this customer.
   * @returns APIConsumerResponse Linked consumer.
   * @throws ApiError
   */
  public static linkPlatformTenantConsumer({
    id,
    requestBody,
  }: {
    /**
     * Customer receiving the app-consumer link.
     */
    id: string,
    requestBody: LinkPlatformTenantConsumerRequest,
  }): CancelablePromise<APIConsumerResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/platform-tenants/{id}/consumers',
      path: {
        'id': id,
      },
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
}
