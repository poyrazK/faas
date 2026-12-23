/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The step that continues an unfinished item.
 */
export type UnfinishedNext = {
  /**
   * Clients map the action to their own command or tool. New actions may be added; treat unknown ones as inspect. A person gives an approve decision on the page in url.
   */
  action: 'review' | 'apply' | 'verify' | 'stage_production' | 'activate_production' | 'promote' | 'wait' | 'inspect' | 'approve';
  label?: string;
  /**
   * Page where a person takes the step, such as an approval page.
   */
  url?: string;
  /**
   * Flags the step passes back, for a first Git preview the continue flags.
   */
  arguments?: Record<string, boolean>;
  requires_approval?: boolean;
  expires_at?: string;
};

