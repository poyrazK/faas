# List an app's instances

An instance is one running copy of your app in its own microVM. An app has
none while it's parked and more than one when traffic needs them. This page
shows how to see an app's instances, what their states mean, and how to park,
wake or restart them.

## List instances

```sh
gregale app instances my-api
```

`gregale ps my-api` is the same command. Without an app name it uses the linked
app.

| Column | Meaning |
|---|---|
| `ID` | the instance's ID |
| `STATE` | where the instance is in its life; see below |
| `RAM_MB` | the RAM it runs with |
| `STARTED` | when it started |
| `LAST_REQUEST` | when it last served a request |
| `WAKE_ID` | the wake that started it; pass it to the [wake timeline](wake-timeline.md) |

`--all` adds the app's recent history, up to the newest 100 instances.
Instances that parked are kept in the history for 30 days. `--json` prints one
JSON object per line, with the fields `id`, `deployment_id`, `state`,
`ram_mb`, `started_at`, `last_request_at`, `parked_at` and `wake_id`, among
others.

## Instance states

| State | Meaning |
|---|---|
| `running` | serving requests |
| `waking` | being restored from a snapshot |
| `cold-booting` | starting without a snapshot |
| `snapshotting` | being saved to a snapshot before it parks |
| `sleeping` | parked: saved to disk, using no RAM |
| `stopped` | stopped, for example after it was replaced |
| `failed` | it couldn't start or keep running |

An app with no `running` instances is parked or waking; its next request wakes
it. See [how scaling to zero works](cold-wake.md).

## In the dashboard

The app's **Instances** page in the dashboard shows the newest 50 instances
with their wake ID, wake method, RAM, deployment, parked reason and how many
times each was replaced for failing its
[health checks](health-checks.md#replace-an-instance-that-stops-answering). An
app whose instances were replaced 3 or more times shows a crash-loop notice.

The page has **Park**, **Wake** and **Restart** buttons.

## Park, wake and restart

```sh
gregale app park my-api      # stop every instance until the next request
gregale app wake my-api      # wake the app before traffic arrives
gregale app restart my-api   # replace the running instances
```

Parking also turns off a [minimum-instances](app-sizing.md#how-many-instances)
floor, unbilled, until the next request wakes the app.

`gregale app wake` also brings back an app that Gregale parked because its
instances kept failing; see
[when an app keeps failing](health-checks.md#when-an-app-keeps-failing).

A restart works only on an app with running instances, and one at a time: a
parked app, or one with a restart already in progress, is refused. There are
two kinds:

- `gregale app restart my-api` parks every running instance with a fresh
  snapshot, then wakes one replacement from it. The app comes back as one
  instance, with its process memory kept.
- `gregale app restart my-api --fresh` starts new instances without a
  snapshot, so they pick up current environment variables and secrets, and
  removes the old ones only once the new ones are ready.

The dashboard's **Restart** button does the first kind. See
[restart an app](app-restart.md) for following a restart and its exit codes.

## Over the API

| Route | What it returns |
|---|---|
| `GET /v1/apps/{slug}/instances` | the app's instances; `?history=true` adds parked history |
| `GET /v1/instances` | instances across your account |
| `POST /v1/apps/{slug}/restart` | starts a restart and returns its `wake_id`; `?fresh=true` for a fresh restart |

## Related

- [Restart an app](app-restart.md)
- [Health checks and restarts](health-checks.md)
- [The wake timeline](wake-timeline.md)
- [Size an app](app-sizing.md)
- [How scaling to zero works](cold-wake.md)
