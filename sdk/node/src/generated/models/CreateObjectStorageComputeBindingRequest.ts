/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
/**
 * Least-privilege S3 access and the environment-variable prefix for an app-to-bucket binding.
 */
export type CreateObjectStorageComputeBindingRequest = {
  label?: string;
  permission: 'read' | 'write' | 'read_write';
  prefix?: string;
  /**
   * Limit the binding's key to object keys under this literal prefix, such as segments/L0/. It must end in / and may not contain *, ? or [, empty segments, or . and .. segments. Requests outside it, unscoped listings and bucket-wide settings are denied. 403 object_storage_key_scopes_unavailable until key-scoped bindings are released to the account.
   */
  key_prefix?: string;
  /**
   * Bind without a stored key. The app receives PREFIX_CREDENTIALS_URI instead of the two key variables and trades its workload identity there for 30-minute credentials, only in the environment the binding was created in. The first keyless binding in an environment also sets AWS_CONTAINER_CREDENTIALS_FULL_URI, AWS_ENDPOINT_URL_S3 and AWS_REGION unless the app already sets any of them. 409 object_storage_keyless_bucket_name_taken when the app already holds a keyless binding on another bucket of the same name in the environment; 403 object_storage_keyless_unavailable until keyless bindings are released to the account.
   */
  keyless?: boolean;
};

