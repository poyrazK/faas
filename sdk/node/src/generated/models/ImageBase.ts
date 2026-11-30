/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * The app's latest uploaded local image: its manifest digest and the layers a redeploy may leave out with reuse_image_base.
 */
export type ImageBase = {
  manifest_digest: string;
  layers: Array<{
    digest: string;
    size: number;
  }>;
};

