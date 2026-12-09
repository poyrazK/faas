/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Protection policy update for a project environment.
 */
export type UpdateProjectEnvironmentRequest = {
  promotion_backup_warn_before_seconds?: number;
  protected?: boolean;
  /**
   * Maximum original capture age for the latest verified portable backup at promotion admission. Zero disables the policy. A positive limit requires a protected environment and an administrator.
   */
  promotion_backup_max_age_seconds?: number;
};

