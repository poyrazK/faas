/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One blocked destination with why it was blocked and how to allow it.
 */
export type AppBlockedEgressDestination = {
  remote_ip: string;
  remote_port: number;
  /**
   * Transport protocol, such as `tcp` or `udp`.
   */
  protocol: string;
  /**
   * Logged attempts in the window. Repeats from one instance within 10 minutes count once.
   */
  attempts: number;
  first_seen: string;
  last_seen: string;
  /**
   * Why the attempt was blocked: `metadata_address` (link-local or
   * cloud metadata), `internal_address` (private or other internal
   * range), `non_tcp` (only TCP may leave an app), `mail_port` (SMTP
   * 25, or 465/587 to a destination outside the allowlist),
   * `forbidden_port` (a port closed on every plan), `port_not_open`
   * (outside 80, 443 and the app's extra ports), `outside_allowlist`,
   * `unresolved_address` (an address the app never looked up through
   * the platform resolver), or `other` (allowed by the current
   * settings).
   *
   */
  reason: 'metadata_address' | 'internal_address' | 'non_tcp' | 'mail_port' | 'forbidden_port' | 'port_not_open' | 'outside_allowlist' | 'unresolved_address' | 'other';
  detail: string;
  fix: string;
  /**
   * CLI command that changes the setting which would allow the destination, when one exists.
   */
  fix_command?: string;
};

