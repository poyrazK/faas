/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Body of POST /v1/projects/_image-uploads: a local image staged for one Compose service of a project apply. `total_size` must be within the plan's image cap.
 */
export type ProjectImageUploadRequest = {
  project_slug: string;
  /**
   * The Compose service name.
   */
  workload: string;
  total_size: number;
  sha256_hex?: string;
  /**
   * The local repository tag, informational only.
   */
  image_name?: string;
  /**
   * The archive leaves out layers of the service app's image base (GET /v1/apps/{app}/image-base); the apply rebuilds the full archive from it.
   */
  reuse_image_base?: boolean;
};

