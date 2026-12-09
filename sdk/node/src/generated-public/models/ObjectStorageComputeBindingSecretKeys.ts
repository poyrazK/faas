/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Names of sealed app secrets written for a compute binding; values are never returned. A keyless binding names credentials_uri instead of access_key_id and secret_access_key.
 */
export type ObjectStorageComputeBindingSecretKeys = {
  endpoint: string;
  region: string;
  bucket: string;
  /**
   * Variable holding the access key ID; absent for a keyless binding.
   */
  access_key_id?: string;
  /**
   * Variable holding the secret access key; absent for a keyless binding.
   */
  secret_access_key?: string;
  addressing_style: string;
  /**
   * Variable holding a keyless binding's loopback credentials URL in the AWS container credentials format.
   */
  credentials_uri?: string;
};

