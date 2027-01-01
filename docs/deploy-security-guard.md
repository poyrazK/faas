# Block deploys that fail security checks

Every app has a security posture report: configuration findings such as
anonymous access or credentialed wildcard CORS, and scan results for each
live image. The deploy guard turns those findings into a gate, so a deploy
with high-severity findings is refused before it goes live.

## Read the posture report

```sh
gregale app security my-api --posture
```

The API is `GET /v1/apps/{slug}/security`. The report also checks that every
live image has usable, digest-matched, recent scan evidence, and flags
missing, incomplete, stale or blocking results with `image_scan_*` finding
codes.

Run it in CI before you turn enforcement on, and fix what it reports.

## Choose a policy

```sh
gregale app security my-api --security-policy warn
gregale app security my-api --security-policy enforce
```

| Policy | Deploys |
|---|---|
| `off` (default) | Findings are reported; deploys are not affected |
| `warn` | Deploys go through, and the policy is explicit, for a staged rollout |
| `enforce` | New deploys are refused while high-severity findings remain |

Changing the policy needs an administrator and MFA.

## What enforce requires of images

For an `enforce` app, promoting an image also needs:

- a fresh, complete scan whose recorded image reference matches the
  deployment, with no high, critical or unknown-severity results. Anything
  else fails the deployment before it is snapshotted;
- a trusted signature, for OCI images, so an image whose publisher is unknown
  cannot be promoted however clean its scan.

This proves the scanned image is the one going live. It does not replace
patching dependencies or reviewing your code.

## When a live app is quarantined

An `enforce` app is checked after it goes live as well. Gregale parks it in
quarantine when its security evidence regresses, for example when a trusted
publisher is removed or its key no longer validates the live image, or the
scan evidence expires or finds a blocking result.

While quarantined, the deployment does not run from any source: public
traffic, service-to-service calls, crons, warm instances, prewarm and app
tasks are refused with `security_posture_blocked`. The posture report names
the quarantined deployment and digest, and the audit event and notification
give the reason.

## Recover a quarantined app

1. Deploy a newer image that is signed by an active trusted publisher and
   has a clean scan.
2. Recover with that deployment's id:

```sh
curl -X POST -H "Authorization: Bearer $GREGALE_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"deployment_id":"<deployment-id>"}' \
  https://api.gregale.dev/v1/apps/my-api/security/recover
```

Recovery needs deploy-write scope and MFA. The deployment must be live, newer
than the quarantine and on a different image digest, and every live canary
needs fresh, complete, digest-matched scan evidence with no high, critical or
unknown findings. Otherwise the call answers 409 and nothing changes. A
successful recovery records an audit event when the app is `active` again.

## Images that never deploy

Separately from the policy, every image build is scanned for abuse tooling.
An image that carries a cryptocurrency miner, a mass port scanner, a flood tool
or a phishing kit fails to deploy with `image_abuse_detected`, and the error
names the rule and the file.

## Related

- [Add security headers like HSTS and X-Frame-Options](security-headers.md)
- [Security](security.md#app-deploy-guard)
