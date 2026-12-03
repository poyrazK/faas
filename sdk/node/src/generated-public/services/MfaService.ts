/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { MFAConfirmRequest } from '../models/MFAConfirmRequest.js';
import type { MFAConfirmResponse } from '../models/MFAConfirmResponse.js';
import type { MFADisableEmailCancelRequest } from '../models/MFADisableEmailCancelRequest.js';
import type { MFADisableEmailCancelResponse } from '../models/MFADisableEmailCancelResponse.js';
import type { MFADisableEmailConfirmRequest } from '../models/MFADisableEmailConfirmRequest.js';
import type { MFADisableEmailConfirmResponse } from '../models/MFADisableEmailConfirmResponse.js';
import type { MFADisableEmailRequest } from '../models/MFADisableEmailRequest.js';
import type { MFADisableEmailResponse } from '../models/MFADisableEmailResponse.js';
import type { MFADisableRequest } from '../models/MFADisableRequest.js';
import type { MFADisableResponse } from '../models/MFADisableResponse.js';
import type { MFAEnrollResponse } from '../models/MFAEnrollResponse.js';
import type { MFARecoverRequest } from '../models/MFARecoverRequest.js';
import type { MFARecoverResponse } from '../models/MFARecoverResponse.js';
import type { MFAVerifyRequest } from '../models/MFAVerifyRequest.js';
import type { MFAVerifyResponse } from '../models/MFAVerifyResponse.js';
import type { RecoveryCodesResponse } from '../models/RecoveryCodesResponse.js';
import type { CancelablePromise } from '../../generated/core/CancelablePromise.js';
import { OpenAPI } from '../../generated/core/OpenAPI.js';
import { request as __request } from '../../generated/core/request.js';
export class MfaService {
  protected static readonly clientConfig?: typeof OpenAPI;
  /**
   * Start MFA enrollment.
   * Returns the TOTP secret, QR PNG, otpauth URL, and 10
   * recovery codes exactly once. The plaintext secret is
   * shown only here; the server stores a sealed copy. Call
   * `/v1/account/mfa/confirm` with the customer's first
   * 6-digit code to commit the enrollment.
   *
   * @returns MFAEnrollResponse Enrollment ready. Render the QR + recovery codes to the customer.
   * @throws ApiError
   */
  public static mfaEnroll(): CancelablePromise<MFAEnrollResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/enroll',
      errors: {
        401: `code: unauthorized`,
        403: `An API key was used, or the account has no password and the browser session signed in more than 15 minutes ago (\`recent_sign_in_required\`): sign in again.`,
        409: `Already enrolled. Call /v1/account/mfa/disable first.`,
        503: `MFA unavailable — host age key not loaded.`,
      },
    });
  }
  /**
   * Finish MFA enrollment with the first TOTP code.
   * Verifies the 6-digit code against the sealed secret
   * and stamps mfa_enrolled_at. Re-issues the current session
   * cookie without the mfa_pending flag; future dashboard logins
   * will require a TOTP verification because enrollment is the
   * customer's explicit opt-in.
   * If the account has a password, current_password is also required
   * to authorize this new factor. An unconfirmed setup secret cannot
   * be used for session verification or recovery.
   *
   * @returns MFAConfirmResponse Enrolled.
   * @throws ApiError
   */
  public static mfaConfirm({
    requestBody,
  }: {
    requestBody: MFAConfirmRequest,
  }): CancelablePromise<MFAConfirmResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/confirm',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `Invalid TOTP code or missing/incorrect current password.`,
        404: `No in-flight enrollment. Call /enroll first.`,
        409: `MFA is already enrolled; use /verify for a subsequent challenge.`,
      },
    });
  }
  /**
   * Step up an mfa_pending session.
   * For already-enrolled customers whose session cookie is
   * mfa_pending. Same TOTP check as /confirm, but does NOT
   * stamp mfa_enrolled_at. Re-issues the cookie without
   * mfa_pending so subsequent requests pass requireMFA.
   *
   * @returns MFAVerifyResponse Stepped up.
   * @throws ApiError
   */
  public static mfaVerify({
    requestBody,
  }: {
    requestBody: MFAVerifyRequest,
  }): CancelablePromise<MFAVerifyResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/verify',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `Invalid code.`,
        409: `MFA setup is incomplete; finish /confirm first.`,
      },
    });
  }
  /**
   * Burn a recovery code to regain access.
   * Use when an enrolled customer's TOTP device is lost. Removes
   * one matching recovery-code hash from the stored set. The last
   * code is reserved for disabling MFA via recovery_code instead.
   * Pending setup material does not authorize recovery.
   *
   * @returns MFARecoverResponse Recovered.
   * @throws ApiError
   */
  public static mfaRecover({
    requestBody,
  }: {
    requestBody: MFARecoverRequest,
  }): CancelablePromise<MFARecoverResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/recover',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `No matching recovery code.`,
        409: `MFA setup is incomplete, or only the last recovery code remains.`,
      },
    });
  }
  /**
   * Replace the recovery codes.
   * Browser sessions with a recent authenticator verification only.
   * Creates a new set of recovery codes, shown once; the previous codes
   * stop working and the account gets an email notice. CSRF: action
   * `mfa_recovery_codes`.
   *
   * @returns RecoveryCodesResponse New recovery codes.
   * @throws ApiError
   */
  public static mfaRegenerateRecoveryCodes({
    requestBody,
  }: {
    requestBody: {
      csrf_token: string;
    },
  }): CancelablePromise<RecoveryCodesResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/recovery-codes',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `CSRF token missing or wrong for a browser session.`,
        401: `code: unauthorized`,
        403: `Recovery codes need a browser session with a recent authenticator verification (\`step_up_required\`); API keys are refused.`,
        409: `Two-factor authentication is not set up.`,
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
   * Opt out of MFA.
   * Clears the TOTP secret, recovery codes, and
   * mfa_enrolled_at. Body must include exactly one of
   * `password` (re-verified against account_passwords)
   * or `recovery_code` (consumed). Leaves mfa_required
   * untouched so an explicit operator/workspace policy remains
   * in force after disable.
   *
   * @returns MFADisableResponse Disabled.
   * @throws ApiError
   */
  public static mfaDisable({
    requestBody,
  }: {
    requestBody: MFADisableRequest,
  }): CancelablePromise<MFADisableResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/disable',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        400: `Both or neither of password/recovery_code set.`,
        401: `Invalid credentials or recovery code.`,
      },
    });
  }
  /**
   * Request email-assisted MFA disable.
   * Sends a one-time confirmation link to the account email and
   * starts a mandatory 24-hour server-side cooldown. A newer
   * request invalidates any earlier link.
   *
   * @returns MFADisableEmailResponse Confirmation email queued.
   * @throws ApiError
   */
  public static mfaDisableEmail({
    requestBody,
  }: {
    requestBody: MFADisableEmailRequest,
  }): CancelablePromise<MFADisableEmailResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/disable-email',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * Cancel a pending email-assisted MFA disable.
   * Cancels every pending email-assisted MFA disable on the account,
   * so its emailed link stops working. A browser session must have
   * passed the second factor; a session from a password reset alone
   * is refused. Signing in with the authenticator app or a recovery
   * code cancels a pending disable too. The owner is emailed when a
   * request is cancelled.
   *
   * @returns MFADisableEmailCancelResponse Pending requests cancelled (`cancelled` is 0 when none was pending).
   * @throws ApiError
   */
  public static mfaDisableEmailCancel({
    requestBody,
  }: {
    requestBody?: MFADisableEmailCancelRequest,
  }): CancelablePromise<MFADisableEmailCancelResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/disable-email-cancel',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        403: `code: forbidden — caller is authenticated but lacks the required scope, OR plan_limit_trusted_signers / plan_limit_secret / etc. when the resource count would exceed the plan cap.`,
      },
    });
  }
  /**
   * Confirm email-assisted MFA disable.
   * Consumes the emailed one-time token after the mandatory
   * 24-hour cooldown and clears the account's MFA state.
   *
   * @returns MFADisableEmailConfirmResponse MFA disabled.
   * @throws ApiError
   */
  public static mfaDisableEmailConfirm({
    requestBody,
  }: {
    requestBody: MFADisableEmailConfirmRequest,
  }): CancelablePromise<MFADisableEmailConfirmResponse> {
    return __request(this?.clientConfig ?? OpenAPI, {
      method: 'POST',
      url: '/v1/account/mfa/disable-email/confirm',
      body: requestBody,
      mediaType: 'application/json',
      errors: {
        401: `Invalid or already-consumed email token.`,
        425: `The 24-hour cooldown has not elapsed.`,
      },
    });
  }
}
