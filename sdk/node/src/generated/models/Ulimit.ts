/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A Compose ulimits entry: a process resource limit. -1 is unlimited.
 */
export type Ulimit = {
  /**
   * The limit's Docker name.
   */
  name: 'core' | 'cpu' | 'data' | 'fsize' | 'locks' | 'memlock' | 'msgqueue' | 'nice' | 'nofile' | 'nproc' | 'rss' | 'rtprio' | 'rttime' | 'sigpending' | 'stack';
  /**
   * The soft limit.
   */
  soft: number;
  /**
   * The hard limit.
   */
  hard: number;
};

