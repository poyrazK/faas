/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * One kernel parameter in dotted form.
 */
export type Sysctl = {
  /**
   * The parameter, such as net.core.somaxconn.
   */
  name: string;
  /**
   * The value written under /proc/sys.
   */
  value: string;
};

