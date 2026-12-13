/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Sysctl } from './Sysctl.js';
import type { TmpfsMount } from './TmpfsMount.js';
/**
 * A Compose service's sysctls, cap_add, cap_drop, shm_size and tmpfs, applied by its guest to the app process (ADR-20261213183620).
 */
export type ContainerOptions = {
  /**
   * Kernel parameters set before the app starts, sorted by name.
   */
  sysctls?: Array<Sysctl>;
  /**
   * Capabilities granted to a non-root app user, without CAP_, sorted.
   */
  cap_add?: Array<string>;
  /**
   * Capabilities removed from the app's bounding set, without CAP_, or just ALL.
   */
  cap_drop?: Array<string>;
  /**
   * Size of /dev/shm; omitted keeps the kernel default.
   */
  shm_size_bytes?: number;
  /**
   * RAM-backed directories mounted before the app starts, sorted by target.
   */
  tmpfs?: Array<TmpfsMount>;
};

