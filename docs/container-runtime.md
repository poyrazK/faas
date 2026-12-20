# How a container runs on Gregale

Each app runs in its own Firecracker microVM, but the process inside starts in
the environment a container runtime gives it. A few details differ from
Docker, and they explain most "works locally, fails here" surprises.

## The process environment

| | Gregale | Docker |
|---|---|---|
| Process user | The image's `USER`. Without one, a registry image runs as root, and an app Gregale builds from a Dockerfile or from source runs as `app` (uid 1000). | The image's `USER`, else root |
| `HOME` | The image or deployment value; else the user's home from `/etc/passwd` when the user can write there; else `/tmp` | The image value, else the passwd home |
| `PATH` | The image or deployment value, else `/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin` | Same |
| Working directory | `WORKDIR`, created for the process user when missing | Same |
| Open files (`ulimit -n`) | 65,536 soft, 1,048,576 hard, unless Compose `ulimits` set it | Depends on the host |
| Hostname | Compose `hostname`, else `gregale` | `hostname`, else the container ID |
| `/etc/hosts` | The image's file, plus `127.0.0.1 localhost` and `10.0.0.2 <hostname>` when missing, then Compose `extra_hosts` | Generated |
| `/tmp` | In-memory tmpfs, up to half the instance's RAM, starting with the image's `/tmp` files | The image's directory on disk |
| `/dev/shm` | tmpfs, up to half the instance's RAM | 64 MB tmpfs |

## Files in /tmp use memory

`/tmp` and `/dev/shm` live in the instance's RAM. Filling them hits your
plan's RAM limit, not a disk-full error. Write large scratch files under the
home directory or the working directory instead; that space counts against
the ephemeral disk allowance.

## Apps built by Gregale run as a regular user

An app that runs as `app` cannot change files its image installed as root. A
startup script that edits a config file in place, such as `sed -i` on a file
under `/usr/local/etc`, fails with `Permission denied`, although the same
image works under Docker, where it runs as root. Write the edited copy to
`/tmp` or the home directory and start from it, or add `USER root` to the
Dockerfile.

## The filesystem is not durable

The root filesystem is ephemeral. Every start can get a fresh one: after a
redeploy, a cold boot, or a move to another node. `VOLUME` and Compose
`volumes:` do not create durable storage. Keep durable state in
[object storage](object-storage.md) or a [database](postgres.md).

Snapshots make wakes fast, but they are a startup optimization, not storage.
The ephemeral disk allowance covers your image's content and filesystem
overhead, so it is not all free scratch space.

## The listening port

Gregale sends requests to one port: an explicit deployment port, otherwise the
image's single exposed TCP port, otherwise 8080. `PORT` holds it. Bind to
`0.0.0.0`, not `127.0.0.1`.

Port 80 works. When a workload uses it, the in-guest metadata endpoint moves
from `169.254.169.254:80` to `169.254.169.254:8775`, so read the metadata URLs
from `FAAS_EVENT_PUBLISH_ENDPOINT`, `FAAS_METADATA_ENV_ENDPOINT` and
`FAAS_SECRETS_RELOAD_ACK_ENDPOINT` rather than hard-coding the address.

## Readiness

A deployed image is ready when its port accepts a TCP connection. Gregale does
not invent a `/healthz` the image never declared. Setting a health path on
the deployment switches to HTTP readiness, which needs a 2xx on that path.

Without a health path, the first public check after readiness only confirms
the route reaches your app at `/`: a 2xx, 3xx, 401, 403 or 404 from the app
counts, so an API does not need a root route. A 429, a 5xx, or a gateway
error still fails.

## What is not supported

- Architectures other than Linux/amd64.
- Privileged mode, host devices, host networking and the Docker socket.
- Durable volumes and host mounts.

## Wakes restore a running process

A parked app wakes from a snapshot of its running process, with its memory as
it was. Random generators and values your code held in memory come back too.
See [random numbers and unique IDs after a snapshot restore](container-randomness.md).

A restore also moves the clock forward by the time the app spent parked.
gunicorn would read that as hung workers and restart one on every wake;
Gregale's Python preload stops that, and a worker that really hangs is still
restarted after `--timeout`. Set `GREGALE_GUNICORN_FREEZE_GUARD=off` to turn
this off.

## Related

- [Fix a container that runs in Docker but not on Gregale](container-troubleshooting.md)
- [Check that an image boots before deploying](container-boot-check.md)
- [Container compatibility](container-compatibility.md#runtime-environment)
