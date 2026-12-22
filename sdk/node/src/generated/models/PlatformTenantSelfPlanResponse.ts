/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { PlatformTenantSelfPlan } from './PlatformTenantSelfPlan.js';
import type { PlatformTenantSelfPlanChange } from './PlatformTenantSelfPlanChange.js';
/**
 * The tenant's plan, any pending change and the plans it may pick.
 */
export type PlatformTenantSelfPlanResponse = {
  current?: PlatformTenantSelfPlan;
  /**
   * False while the tenant is on a plan the owner did not offer; only the owner moves it then.
   */
  can_change: boolean;
  pending_change?: PlatformTenantSelfPlanChange;
  /**
   * Plans the tenant may pick, smallest first; empty when it cannot change.
   */
  offered: Array<PlatformTenantSelfPlan>;
};

