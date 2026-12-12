package api

import "net/url"

// Keyless bucket bindings (ADR-20261208152756): a compute binding whose app
// trades its workload identity for short-lived credentials instead of
// receiving a stored key.

// ObjectStorageKeylessCapability releases keyless bindings to an account.
const ObjectStorageKeylessCapability = "object-storage-keyless-bindings"

// ObjectStorageKeylessCredentialsURISuffix names the variable holding a
// keyless binding's loopback credentials URL: <PREFIX>_CREDENTIALS_URI.
const ObjectStorageKeylessCredentialsURISuffix = "_CREDENTIALS_URI"

// ObjectStorageKeylessBindingSuffixes are the variables every keyless binding
// sets, after its prefix: four settings and the credentials URL. A keyed
// binding sets _ACCESS_KEY_ID and _SECRET_ACCESS_KEY instead of the URL.
var ObjectStorageKeylessBindingSuffixes = []string{"_ENDPOINT", "_REGION", "_BUCKET", "_ADDRESSING_STYLE", ObjectStorageKeylessCredentialsURISuffix}

// ObjectStorageKeylessAWSDefaults are the unprefixed AWS SDK variables the
// first keyless binding in an environment sets, all or none, so a default S3
// client needs no configuration: the container credentials URL, the S3
// endpoint and the region.
var ObjectStorageKeylessAWSDefaults = []string{WorkloadCredentialsEnv, WorkloadS3EndpointEnv, "AWS_REGION"}

// ObjectStorageKeylessAWSDefaultBlockers are variables that, when the app
// already sets any of them, keep a keyless binding from setting the AWS SDK
// defaults: the app configures AWS itself.
var ObjectStorageKeylessAWSDefaultBlockers = []string{WorkloadCredentialsEnv, WorkloadS3EndpointEnv, "AWS_REGION", "AWS_DEFAULT_REGION"}

// WorkloadObjectCredentialsURL is the loopback credentials URL for one bucket.
func WorkloadObjectCredentialsURL(bucket string) string {
	return WorkloadObjectCredentialsEndpoint + "?bucket=" + url.QueryEscape(bucket)
}
