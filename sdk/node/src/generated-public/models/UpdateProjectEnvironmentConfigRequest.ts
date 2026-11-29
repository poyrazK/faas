/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Non-secret JSON configuration to append as a new environment version.
 */
export type UpdateProjectEnvironmentConfigRequest = {
  values: Record<string, any>;
  /**
   * The version the caller read. When set, the write answers 409
   * `project_environment_config_changed` if another version was stored
   * since; 0 means the environment had no configuration
   * (ADR-20261128195037 §1.6).
   *
   */
  expected_version?: number;
};

