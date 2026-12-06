# Registry credentials

Registry credentials let Gregale pull private OCI images during a deployment.

```bash
gregale registry list --app APP_ID
printf '%s\n' "$REGISTRY_TOKEN" | gregale registry set --app APP_ID --registry registry-1.docker.io --user USER --password-stdin
gregale registry delete --app APP_ID --registry registry-1.docker.io
```

If you already ran `docker login`, reuse that credential instead of typing it
again. `--docker-config` reads the Docker config (`config.json` or the directory
holding it), including credential helpers such as `osxkeychain`, `desktop` or
`ecr-login`:

```bash
gregale registry set --app APP_ID --registry ghcr.io --docker-config ~/.docker
gregale deploy --image ghcr.io/acme/api@sha256:<digest> --docker-config ~/.docker
gregale doctor --image ghcr.io/acme/api:1.2 --docker-config ~/.docker
```

`deploy --image --docker-config` saves the credential for the image's registry
to the app before it submits the deployment, as `registry set` does, so later
pulls of that registry for the app use it too. `doctor` and `deploy check` use it
only to read the image's metadata from your machine and store nothing. A Docker
config that holds only an identity token for the registry cannot be used; pass a
username with a password or access token instead.

The CLI prompts for the secret and sends it over the authenticated API; it never prints the value. The service stores write-only credential metadata, redacts credential fields from events and logs, and uses the credential only for the selected registry host. The credential is sent only to an HTTPS token endpoint; a registry whose authentication challenge names a plain-HTTP token endpoint fails the pull instead.

Image runs (`gregale run`) take the credential per run instead:
`--registry-username USER` with the password from `--registry-password-stdin`,
`GREGALE_REGISTRY_PASSWORD` or a prompt, or from a Docker config with
`--docker-config ~/.docker`. It is stored sealed on the image's
runner job, for the image's registry only, and refreshed by every run that
passes it. See [image runs](image-runs.md).

A Dockerfile build uses the same credentials for its `FROM` images, so an app can
build on a private base image.
The build log names the registries it authenticates to. Such a build never reuses
a warm builder, and its cached image is reused only by the same app. An ECR access
key cannot be used for `FROM` images; store an ECR password with the username `AWS`
for those, or build on a public base.

## Compose projects

A Compose project's `image:` services can pull from private registries with a
credential stored on the project. Every app in the project uses it for that
registry, unless the app holds its own credential for the same registry, which
wins.

```bash
gregale registry list --project shop
printf '%s\n' "$REGISTRY_TOKEN" | gregale registry set --project shop --registry https://ghcr.io --user USER --password-stdin
gregale registry delete --project shop --registry https://ghcr.io
```

A project deploy with `--docker-config ~/.docker` reads the credential for each
registry the Compose file's images use from that Docker config and saves it to
the project when the deploy applies. That works on the project's first deploy,
before the project exists. Registries the config has no entry for are treated
as public. Gregale never reads your Docker config unless you pass
`--docker-config`.

Before a project deploy changes anything, Gregale checks that it can pull every
registry `image:` with the credential that pull would use: the deploy's own,
then the app's, then the project's, then none. If a registry refuses an image,
or does not have it, the deploy and its plan (`deploy check`) fail with
`registry_image_unavailable`, naming each service, image and registry and how to
add the credential. When the check cannot reach a registry, the deploy goes
ahead and the pull reports any error.

## Cloud registries


| Registry | `--registry` | `--user` | Password |
|---|---|---|---|
| Amazon ECR | `<account>.dkr.ecr.<region>.amazonaws.com` | An IAM access key ID (`AKIA…`) | The secret access key |
| Google Artifact Registry | `<region>-docker.pkg.dev` | `_json_key_base64` | The base64-encoded service account key |
| Azure Container Registry | `<name>.azurecr.io` | A service principal's application ID, or a repository token's name | Its secret or token password |

- **ECR.** Gregale exchanges the access key for ECR's 12-hour registry password at pull time and never sends the key to the registry. Use an IAM user that has only the `AmazonEC2ContainerRegistryReadOnly` policy. Temporary keys (`ASIA…`) are not accepted. A stored `AWS` username with an ECR password also works, until the password expires 12 hours later.
- **Artifact Registry.** Grant the service account `roles/artifactregistry.reader`.
- **ACR.** Grant the `AcrPull` role, or use a token scoped to the repository.

Docker Hub limits pulls without a credential per IP address. Where Gregale has
a Docker Hub mirror configured (such as `mirror.gcr.io`), deploys and Dockerfile
builds read public Docker Hub images through it first. A pull that
uses a stored credential always goes to Docker Hub itself; the credential is
never sent to a mirror.

Prefer short-lived, read-only registry tokens. Pin production images by digest and use `gregale deploy --dry-run` to confirm the image can be resolved before changing an app.
