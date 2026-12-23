/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A tenant's plan change: an upgrade applies from the next minute, a downgrade from the next UTC month, and a cancel drops a pending downgrade.
 */
export type PlatformTenantSelfPlanChange = {
  plan_id: string;
  plan_name: string;
  kind: 'upgrade' | 'downgrade' | 'cancel';
  effective_from: string;
};

