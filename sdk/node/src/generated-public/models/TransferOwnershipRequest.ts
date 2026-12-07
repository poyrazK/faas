/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * POST /v1/orgs/{slug}/transfer_ownership body. The new owner
 * must already be an active member of the org; the previous
 * owner becomes admin on success.
 *
 */
export type TransferOwnershipRequest = {
  new_owner_account_id: string;
};

