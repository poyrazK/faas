/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * What a function adds to its runtime's base image. Packages install first, then the commands run in order, as root in the build, before the function's source is copied in.
 */
export type FunctionImage = {
  /**
   * System packages of the runtime's distribution: Debian on node24 and python312, Alpine on node22 and go124-alpine, Wolfi on python313. An entry may pin the distribution's version as name=version.
   */
  packages?: Array<string>;
  /**
   * Shell commands, one image layer each.
   */
  run?: Array<string>;
};

