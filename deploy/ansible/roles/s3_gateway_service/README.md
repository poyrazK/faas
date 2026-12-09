# s3_gateway_service

Installs the optional `faas-s3-gatewayd` control-plane service and routes
`s3.gregale.dev` through the existing Caddy edge to its loopback data listener.
The customer protocol stays fixed at path-style SigV4 in `us-east-1`; the JSON
registry selects the interchangeable upstream provider.

The role is intentionally opt-in. Add these inventory variables and run the
normal control-plane bootstrap:

```yaml
faas_object_storage_gateway_managed: true
faas_object_storage_gateway_enabled: true
faas_object_storage_config_src: /operator/config/object-storage.json
faas_object_storage_gateway_edge_mode: proxied  # or direct for DNS-only TLS origin
# S3/R2/OVH only; omit for attached or impersonated GCS ADC:
faas_object_storage_provider_env_src: /operator/secrets/object-storage.env
```

The provider environment file contains only the variables named by the JSON
registry, for example `OVH_S3_ACCESS_KEY=...`. It is installed root-only and
loaded by systemd into `apid` and `s3-gatewayd`. Switching to an ADC backend
and clearing `faas_object_storage_provider_env_src` removes any stale file.
Never put secret values in the JSON.

Give each S3 backend a second provider user for the gateways and name it
with `gateway_access_key_env` and `gateway_secret_key_env` (and
`gateway_session_token_env` if it uses one). `s3-gatewayd` and
`gatewayd-public` then reach the provider with it, while `apid` keeps the
credential named by `access_key_env`, the only one that creates and deletes
buckets (ADR-20261031122757). A backend without the gateway fields keeps one
credential for all three. The gateway credential needs, on the backend's
buckets (`gregale-*`):

- objects: get, head, put, copy, delete, versions, tagging, retention and
  legal hold;
- listing and multipart: `ListBucket`, `ListBucketVersions`,
  `ListBucketMultipartUploads`, `ListMultipartUploadParts` and
  `AbortMultipartUpload`;
- the bucket settings the S3 API forwards: get and put of versioning,
  encryption and Object Lock configuration.

It must not allow `CreateBucket`, `DeleteBucket`, `PutBucketCORS`,
`PutBucketPolicy` or `PutBucketAcl`. On OVH, create a second S3 user in the
same project and import a policy with those actions. Add the gateway fields
only once `apid`, `s3-gatewayd` and `gatewayd-public` all run a release that
knows them: older releases refuse a registry with unknown fields.

On a compute node (`FAAS_S3_GATEWAY_ROLE=compute-only`, ADR-20261031122757)
the gateway refuses to start unless the storage seal domain is staged and no
fleet or host identity is (`FAAS_HOST_AGE_IDENTITY_PATH` unset), every backend
names a gateway credential, and `transfer.max_bytes_per_second` sets its port
share. No gateway runs the provider usage export: `apid` does, with the
bucket-admin credential and the OVH application keys, so a compute node needs
neither.

Installing or changing the registry/provider environment also restarts
`faas-gatewayd-public`. That daemon reads the registry at boot; restarting it
here is required for public bucket mounts to become active when storage is
provisioned after the edge service. Its socket remains bound during the
restart. The proxied Caddy route pins `Accept-Encoding: identity` on the
origin hop because Cloudflare can rewrite that header before Caddy, which
would invalidate SigV4 signatures. The direct route preserves the signed header.

For `proxied`, use `deploy/object-storage.example.json` or the GCS example
and a proxied Cloudflare record for `s3.gregale.dev`. The registry declares
`transfer.profile: proxied` and caps single PUTs/parts at 64 MiB. Bypass cache,
URL normalization, redirects, response transforms and interactive challenges;
the CDN's duration ceilings still apply.

For larger requests, use `deploy/object-storage.direct.example.json`, set
`faas_object_storage_gateway_edge_mode: direct`, and configure DNS-only routing
to the Caddy TLS origin. This example allows 512 MiB single PUTs and 1 GiB parts, 5 TiB
multipart objects, a two-hour combined transfer budget, four uploads, a 2 GiB
aggregate single-PUT spool and a 1 GiB free-space reserve. Allocate sufficient
spool disk and account/provider budgets before enabling it. The role does not
change DNS. The branded hostname, SigV4 region and path/query bytes stay fixed.

Registry `transfer.profile` and the inventory edge mode must match. During an
upgrade, add the explicit profile to older registries: an omitted runtime
profile preserves old byte limits using direct semantics. The role defaults
to proxied and refuses a mismatched configuration before updating Caddy.
Caddy transport deadlines follow `transfer.timeout_seconds` plus the existing
five-second settlement allowance; provider request replay remains disabled.
The APID drop-in routes managed PostgreSQL backup and verification transfers
to the colocated S3 gateway on loopback. The gateway verifies the original
SigV4 host and applies its managed archive transfer deadline on that path.
The runtime `s3_enabled` flag remains false until an operator explicitly flips
it after deployment qualification and the branded smoke test pass. Local fixtures
qualify the implementation without contacting real storage providers.
