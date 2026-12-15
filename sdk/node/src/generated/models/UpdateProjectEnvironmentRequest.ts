/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Protection update for a project environment: whether it is protected, its promotion backup policy, how long its held changes wait for a decision, and which channels hear about them. Omitted fields stay as they are; at least one is required.
 */
export type UpdateProjectEnvironmentRequest = {
  promotion_backup_warn_before_seconds?: number;
  protected?: boolean;
  /**
   * How long a held change waits for a decision, 60 to 20160 minutes; 0 restores the default 72 hours.
   */
  change_expiry_minutes?: number;
  /**
   * Names of Slack or email notification channels told when a change is held, approved, rejected or expires; empty tells none.
   */
  notify_channels?: Array<string>;
  /**
   * Maximum original capture age for the latest verified portable backup at promotion admission. Zero disables the policy. A positive limit requires a protected environment and an administrator.
   */
  promotion_backup_max_age_seconds?: number;
};

