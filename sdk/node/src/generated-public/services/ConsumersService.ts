/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { ConsumerCredentialField } from '../models/ConsumerCredentialField.js';
import type { ConsumerCredentialFieldsResponse } from '../models/ConsumerCredentialFieldsResponse.js';
import type { ConsumerCredentialsResponse } from '../models/ConsumerCredentialsResponse.js';
import type { ConsumerIdentityListResponse } from '../models/ConsumerIdentityListResponse.js';
import type { PutConsumerCredentialFieldRequest } from '../models/PutConsumerCredentialFieldRequest.js';
import type { PutConsumerCredentialRequest } from '../models/PutConsumerCredentialRequest.js';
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
}
