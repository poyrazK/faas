/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Per-app usage for one month: GB-hours consumed, request count, and an informational CPU-µs field. The CPU dimension is observable but not yet billed.
 */
export type UsageResponse = {
  app_id: string;
  /**
   * The app's slug, kept for an app deleted since; absent when the app row is gone.
   */
  app_slug?: string;
  /**
   * sandbox when the row is a sandbox session's running time and app_id is the session's id (ADR-20261214155209 amendment 1); absent for apps.
   */
  kind?: 'sandbox';
  mb_seconds: number;
  requests: number;
  included_gb_hours: number;
  /**
   * Cumulative host cgroup CPU-µs (informational; not billed).
   */
  cpu_usec?: number;
  /**
   * Per-app monthly HTTP response bytes the gateway forwarded (informational; not billed). Diagnostic subset of canonical net_tx_bytes and never added to it.
   */
  tx_bytes?: number;
  /**
   * Per-app monthly byte delta on root-side vethHost.rx_bytes. Canonical optional egress-billing source; informational while the provider policy is off. Includes Ethernet framing — the same kernel counter used by shaping.
   */
  net_tx_bytes?: number;
  /**
   * Per-app monthly byte delta on root-side vethHost.tx_bytes (root→guest = ingress; informational; not billed). Mirror of `net_tx_bytes` for the inbound direction. Same sysfs source — `/sys/class/net/<vethHost>/statistics/tx_bytes`.
   */
  net_rx_bytes?: number;
  /**
   * Per-app monthly count of WAKE_RESTORE→WAKE_COLD_BOOT transitions observed (informational; not billed). Source: The scheduler instancestats.Poller → the metering service Sampler.
   */
  cold_boots?: number;
};

