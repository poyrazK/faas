/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The plan an agent connection may upgrade the account to without asking.
 */
export type AgentPlanMandateResponse = {
  /**
   * False when the agent has no mandate or it expired: every upgrade asks a person.
   */
  active: boolean;
  /**
   * The mandate's ceiling; absent when it is not active.
   */
  max_plan?: 'hobby' | 'pro' | 'scale';
  /**
   * That plan's monthly list price in cents, before tax.
   */
  max_monthly_price_cents?: number;
  /**
   * When the mandate ends.
   */
  expires_at?: string;
  /**
   * When a person last set it.
   */
  created_at?: string;
};

