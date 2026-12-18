/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { DeploymentResponse } from '../models/DeploymentResponse.js';
import type { UploadSessionResponse } from '../models/UploadSessionResponse.js';
import type { UploadStartRequest } from '../models/UploadStartRequest.js';
import type { UploadStartResponse } from '../models/UploadStartResponse.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class UploadsService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Open a resumable upload session.
   * @returns UploadStartResponse Session opened.
   * @throws ApiError
   */
  public static startUpload({
    requestBody,
  }: {
    requestBody: UploadStartRequest,
  }): CancelablePromise<UploadStartResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/uploads',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        401: `code: unauthorized`,
        404: `code: not_found`,
        413: `code: source_too_large`,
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
   * Discover resumable session state and current offset.
   * @returns UploadSessionResponse Current session state.
   * @throws ApiError
   */
  public static getUploadSession({
    id,
  }: {
    /**
     * Upload session id (returned by POST /v1/uploads).
     */
    id: string,
  }): CancelablePromise<UploadSessionResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'GET',
      url: '/v1/uploads/{id}',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
      },
    });
  }
  /**
   * Append a chunk to an open session.
   * @returns string Bytes accepted.
   * @throws ApiError
   */
  public static appendUpload({
    id,
    uploadOffset,
    requestBody,
  }: {
    /**
     * Upload session id (returned by POST /v1/uploads).
     */
    id: string,
    /**
     * Absolute byte offset the client claims the server is at.
     */
    uploadOffset: number,
    requestBody: Blob,
  }): CancelablePromise<string> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'PATCH',
      url: '/v1/uploads/{id}',
      path: {
        'id': id,
      },
      headers: {
        'Upload-Offset': uploadOffset,
      },
      body: requestBody,
      mediaType: 'application/offset+octet-stream',
      responseHeader: 'Upload-Offset',
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        404: `code: not_found`,
        409: `code: conflict`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
        413: `code: payload_too_large — the PATCH chunk body exceeds the per-plan or per-account cap. Distinct from \`source_too_large\` (POST /v1/uploads when total_size exceeds SourceTarballMaxMB), this fires mid-upload when the customer's chunk size or accumulated spool crosses the limit.`,
      },
    });
  }
  /**
   * Cancel an open session (removes the .part file).
   * @returns void
   * @throws ApiError
   */
  public static cancelUpload({
    id,
  }: {
    /**
     * Upload session id (returned by POST /v1/uploads).
     */
    id: string,
  }): CancelablePromise<void> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'DELETE',
      url: '/v1/uploads/{id}',
      path: {
        'id': id,
      },
      errors: {
        404: `code: not_found`,
        409: `code: conflict`,
      },
    });
  }
  /**
   * Finalize the session, validate the tarball, enqueue the build.
   * @returns DeploymentResponse Deployment created.
   * @throws ApiError
   */
  public static commitUpload({
    id,
    deploymentAttemptId,
  }: {
    /**
     * Upload session id to finalize (returned by POST /v1/uploads).
     */
    id: string,
    /**
     * Persist a random opaque ID before submission to recover lost acceptance
     * replies. The accepted attempt remains bound to its original deployment,
     * including after failure or supersession. Missing receipts never authorize
     * resubmission. Independent from Idempotency-Key replay.
     * Concurrent accepted/in-progress attempts may return 409 with
     * deployment_attempt_accepted or deployment_attempt_pending; recover
     * acceptance using the receipt instead of treating that conflict as rejection.
     *
     */
    deploymentAttemptId?: string,
  }): CancelablePromise<DeploymentResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/uploads/{id}/commit',
      path: {
        'id': id,
      },
      headers: {
        'Deployment-Attempt-ID': deploymentAttemptId,
      },
      errors: {
        400: `code: bad_request — generic 400 envelope. Specific codes (missing Upload-Offset header on PATCH /v1/uploads/{id}, malformed JSON body, plan cap exceeded as \`source_too_large\`) ship as the \`code\` field.`,
        404: `code: not_found`,
        409: `Upload session conflict, build_secret_unavailable for missing or restricted build secrets, or application_standards_pending while inherited controls await persistence.`,
        410: `code: upload_session_expired — the resumable-upload session has been swept by the reaper and cannot be appended to or committed. The CLI is expected to detect this on the first PATCH/COMMIT after expiry and mint a fresh session.`,
        503: `A source build could not read secret metadata (build_secret_check_unavailable). Retry when the store recovers.`,
      },
    });
  }
}
