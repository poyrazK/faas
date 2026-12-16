# Fix a container that runs in Docker but not on Gregale

Most images that run under `docker run` deploy unchanged. When one doesn't,
the cause is usually one of a short list: the listening address, the user,
memory, the platform, or something the image expects from Docker that a
microVM does not provide. Start with a local boot check, which catches most of
them before you deploy:

```sh
gregale doctor --image ghcr.io/acme/api:1.2 --boot --healthcheck-path /healthz
```

## Nothing answers on the port

The app must listen on `0.0.0.0:$PORT`. Two mistakes cause most failures:

- **Bound to `127.0.0.1` or `localhost`.** That address is only reachable
  from inside the VM. Bind to `0.0.0.0`.
- **A fixed port that is not `$PORT`.** Gregale picks the port from the
  deployment, else the image's single exposed TCP port, else 8080. Read
  `PORT` from the environment, or make `EXPOSE` match the port you listen on.

`gregale doctor --boot` reads the container's listening sockets and names
which of these it found. An image that declares several TCP ports leaves the
default ambiguous; `gregale deploy check --image REF` warns about it, and
`--strict` turns the warning into a failure.

## Permission denied at startup

An app that Gregale builds from a Dockerfile or from source runs as `app`
(uid 1000) when the Dockerfile has no `USER`. Docker would run it as root. A
startup script that edits a file the image installed as root, such as `sed -i`
on a config under `/usr/local/etc`, fails with `Permission denied`.

Write the edited copy to `/tmp` or the home directory and start from it, or
add `USER root` to the Dockerfile. Registry images without `USER` run as
root, as under Docker.

## Killed for memory

| Symptom | Cause | Fix |
|---|---|---|
| `boot_oom_killed` in a boot check, or restarts after deploy | The app needs more RAM than it has | `gregale app update APP --ram MB`, leaving some headroom |
| A Compose service runs out of memory right away | New project services without `memory` start with 128 MB | Declare `deploy.resources.limits.memory`, or raise it with `--ram` |
| Memory fills up while writing files | `/tmp` and `/dev/shm` are in RAM | Write large scratch files under the home or working directory |

## The image is refused

| Error | Cause | Fix |
|---|---|---|
| The image is refused for its platform | The image has no Linux/amd64 variant, for example an arm64 image built on an Apple silicon Mac | Build for amd64: `docker buildx build --platform linux/amd64 …` |
| `source_too_large` | A local image archive is larger than your plan's app layer (256 MB Free, 512 MB Hobby, 1 GB Pro, 2 GB Scale) | Shrink the image, or deploy it from a registry |
| `app_layer_too_large` | While assembling, the layers wrote more than twice your plan's ephemeral disk allowance, or more than 2,000,000 files, directories and links. Content a later layer deletes still counts. | Use a multi-stage build so deleted files never reach the final layers |
| `image_manifest_invalid` | The start command is missing, not executable, a directory or a broken link, or a shell-form command has no `/bin/sh` in the image | Fix the `ENTRYPOINT` or `CMD`, or install the shell |

## The health check never passes

- **The check calls `curl` or `wget` and the image lacks it.** A check that
  only fetches the service's own port with `curl` or `wget` runs from the
  platform instead, so it needs neither. Other command checks run inside the
  image and need their tools installed.
- **The health path redirects to your public `https://` URL.** Redirects
  outside the container fail the check. Serve the health path without a
  redirect.
- **The app rejects the host name.** Frameworks that allow-list hosts, such as
  Django `ALLOWED_HOSTS` or Rails `config.hosts`, need the app's Gregale host
  name.
- **Startup takes longer than allowed.** Raise the startup deadline with
  `x-gregale-startup-deadline`, up to 30 s on Free and Hobby, 60 s on Pro and
  120 s on Scale, or make startup faster.

See [Docker health checks on Gregale](container-healthchecks.md).

## Files disappear

The root filesystem is ephemeral. A redeploy, a cold boot or a move to another
node can start from a fresh one, and `VOLUME` or Compose `volumes:` do not
make storage durable. Keep durable state in object storage or a database.

## Services cannot reach each other

Docker addresses such as `http://billing:8080` and `host.docker.internal` do
not resolve on Gregale. Call another service at `http://billing.internal:10081`,
or declare it in `depends_on` and read `GREGALE_SERVICE_BILLING_URL`. Compose
values that use the Docker form are rewritten on reviewed deploys. See
[Call one Compose service from another](compose-service-calls.md).

## The app does not shut down cleanly

Gregale sends the stop signal to the process it started. A start command such
as `cd src && node server.js` runs under `/bin/sh`, which does not pass the
signal on. Use `cd src && exec node server.js`, or set `stop_signal` if your
app expects another signal.

## Duplicate IDs or tokens after a wake

A woken app resumes from a snapshot of its memory, so a random generator or a
value drawn at startup can repeat across instances. See
[random numbers and unique IDs after a snapshot restore](container-randomness.md).

## A private image will not pull

Pass `--docker-config ~/.docker` if you are signed in with `docker login`, or
store a credential on the app; see
[registry credentials](registry-credentials.md). A registry download may wait
up to 60 seconds for headers or for its next bytes, and up to 30 minutes in
total.

## Related

- [How a container runs on Gregale](container-runtime.md)
- [Check that an image boots before deploying](container-boot-check.md)
- [Container compatibility](container-compatibility.md)
