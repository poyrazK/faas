/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * A Compose tmpfs mount.
 */
export type TmpfsMount = {
  /**
   * Absolute directory the tmpfs is mounted at.
   */
  target: string;
  /**
   * Size in bytes, at most half the guest's RAM; omitted is the kernel default.
   */
  size_bytes?: number;
  /**
   * Permission bits; omitted means 01777.
   */
  mode?: number;
  /**
   * Mount without execute permission.
   */
  noexec?: boolean;
};

