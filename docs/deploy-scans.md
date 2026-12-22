# Read a deployment's vulnerability and secret scans

Gregale scans every app deployment's image twice: for known vulnerabilities in
its packages, and for credentials left in its files. Both scans are in beta on
every plan and need no setup.

- The **vulnerability scan** is a report. It never stops a deploy unless the
  app's [security policy](security.md) is `enforce`.
- The **secret scan** fails a deploy when the image contains a real credential,
  such as a live Stripe key or a private key.

## Read the scans

```sh
gregale deployment DEPLOYMENT_ID --show-scan --show-secret-scan
```

Find the deployment ID with `gregale release list --app my-api`. The
vulnerability part looks like this:

```text
scan_status:   complete
scanned_at:    2026-12-16T19:48:12Z
scanner_version: 0.116.0
severity_counts: C=0 H=0 M=1 L=2 U=0
vulnerabilities: 3
  - CVE-2025-60876 [MEDIUM] busybox 1.37.0 (fixed in )
```

`C`, `H`, `M`, `L` and `U` count critical, high, medium, low and unknown
findings. An empty `fixed in` means no fixed version exists yet.

Over the API:

| Route | What it returns |
|---|---|
| `GET /v1/deployments/{id}/scan` | the vulnerability scan |
| `GET /v1/deployments/{id}/secret-scan` | the secret scan's findings, or `404` when there are none |

## Vulnerability scan

The scan runs [Grype](https://github.com/anchore/grype) against the exact image
that was built, shortly after the build. It usually finishes within a minute
of the deploy.

| Field | Meaning |
|---|---|
| `status` | `pending`, `complete`, `failed` or `skipped` |
| `severity_counts` | findings per severity: `critical`, `high`, `medium`, `low`, `unknown` |
| `vulnerabilities` | each finding's `id` (such as a CVE), `severity`, `package`, `version` and `fixed_in` |
| `image_digest` | the image the scan ran against |
| `scanner_version`, `scanner_db_version`, `scanner_db_built_at` | which Grype and vulnerability database produced the result |

A failed or skipped scan doesn't affect the deploy. To fix findings, update
the base image or the package, then deploy again.

### Block deploys on scan results

Set the app's security policy to `enforce`:

```sh
gregale app security my-api --security-policy=enforce
```

Then a new image goes live only with a fresh, complete scan of that exact
image and no high, critical or unknown findings. Otherwise the deploy fails
before it serves traffic. See [Security](security.md) for everything else
`enforce` checks.

## Secret scan

The secret scan reads the files in your app's image and its sidecar images
and looks for credential formats:

| Fails the deploy | Recorded only |
|---|---|
| Stripe live keys, GitHub tokens, AWS access keys, OpenAI, Anthropic and Google API keys, Gregale deploy tokens, private key blocks | Stripe test keys and other values that only look like secrets |

A deploy that contains a credential from the first column fails with
`image_secret_detected`. Every finding, blocking or not, is listed under
`--show-secret-scan` with its file, line, provider and a shortened snippet
(the first 6 and last 4 characters), never the full value.

When the scan finds nothing, there's nothing to list: `--show-secret-scan`
reports that the secret scan is not available, and the API answers `404`.

To fix a finding, remove the credential from the image, rotate it with its
provider, and pass it at runtime with [secrets](secrets.md) instead.

Before upload, the CLI also checks `.env` files in your source and redacts
credential-shaped values; see [what gets uploaded](deploys.md#what-gets-uploaded).
Function deploys don't get the image secret scan.

## Related

- [Security](security.md)
- [Block deploys that fail security checks](deploy-security-guard.md)
- [Add, change and remove secrets for an app](secrets-set.md)
- [Deploys](deploys.md)
