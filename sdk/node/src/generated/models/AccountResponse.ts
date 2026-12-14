/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { AccountAbuseHold } from './AccountAbuseHold.js';
import type { AccountLimits } from './AccountLimits.js';
import type { AppAgentBinding } from './AppAgentBinding.js';
import type { KeyOrg } from './KeyOrg.js';
/**
 * Account profile: id, email verification state, plan, status, limits snapshot, current-month usage, deployed-app count, and developer-environment count.
 */
export type AccountResponse = {
  id: string;
  email: string;
  /**
   * Account creation time in UTC. Omitted when unavailable.
   */
  created_at?: string;
  email_verified: boolean;
  /**
   * Optional display name; absent when unset.
   */
  display_name?: string;
  /**
   * 30-day verification deadline; present only while email_verified is false.
   */
  email_verification_grace_ends_at?: string;
  plan: 'free' | 'hobby' | 'pro' | 'scale';
  status: 'active' | 'past_due' | 'suspended' | 'deleted_pending';
  limits: AccountLimits;
  usage_gb_hours: number;
  app_count: number;
  /**
   * Live `gregale dev` environments; these do not consume deployed_apps slots.
   */
  developer_app_count: number;
  github_install_id?: string | null;
  plan_change_status?: string;
  requested_plan?: 'free' | 'hobby' | 'pro' | 'scale';
  effective_at?: string;
  /**
   * Legal business name used on future invoices.
   */
  business_name?: string;
  /**
   * Free-form billing address used on future invoices.
   */
  billing_address?: string;
  /**
   * Customer tax/VAT identifier used on future invoices.
   */
  tax_id?: string;
  /**
   * Scopes of the API key that authenticated this request; absent for a dashboard session. An agent key (scope agent) lists the tools the hosted MCP server offers it.
   */
  key_scopes?: Array<string>;
  key_app?: AppAgentBinding;
  key_org?: KeyOrg;
  /**
   * Slugs of the projects the authenticating key is limited to; absent when the key reaches every project.
   */
  key_projects?: Array<string>;
  abuse_hold?: AccountAbuseHold;
};

