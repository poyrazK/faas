/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Network policy for a disposable run. The default is loopback only.
 */
export type ExecutionNetworkPolicy = {
  /**
   * none is loopback only, without DNS or public egress. allowlist reaches only the domains in allow, on TCP 80 and 443; it needs a paid plan and a control plane that lists it in network_modes.
   */
  mode: 'none' | 'allowlist';
  /**
   * Lowercase public domain names an allowlist run may reach. A name covers every name below it. Addresses, ports and wildcards are refused.
   */
  allow?: Array<string>;
};

