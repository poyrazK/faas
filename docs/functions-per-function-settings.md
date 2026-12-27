# Set RAM, timeouts, env and secrets for each function

Each entry in a [functions project](functions-several-in-one-project.md) can
set its own app's resources and configuration. Gregale applies them to the
function's app before its deployment is built, and creates the app first when
the function is new.

## Set resources and timeouts

```yaml
functions:
  - name: users
    root: functions/users
    ram_mb: 512                   # within the plan's RAM per app
    request_timeout_s: 120        # within the plan's request ceiling
    idle_timeout_s: 60            # how long it stays warm after a request
    min_instances: 1              # applied after the deploy (Hobby and above)
    concurrency: 16               # requests one worker serves at once
```

A key you leave out keeps the app's current setting. `concurrency` is the
function's `function_concurrency`; see [Let one function worker serve several
requests at once](functions-concurrency.md).

To add system packages, set `image:`; see [Add system packages to a
function](functions-image-in-code.md).

## Plain values with `env:`

```yaml
functions:
  - name: users
    root: functions/users
    env:
      LOG_LEVEL: info
```

`env:` sets plain values. Keys it does not list are kept; remove one with
`gregale env unset`. To make `env:` the function's whole env, set
`prune_env: true`: each deploy then removes every other key and prints which.
Secrets and environment-scoped values are never removed this way.

## Pass secrets from your shell

```yaml
functions:
  - name: users
    root: functions/users
    secrets_from_env: [DATABASE_URL, STRIPE_KEY]
```

`secrets_from_env` names secrets whose values are read from your environment
when you deploy, then sealed. The values never go in the file. A name you have
not exported keeps the secret the app already has. A secret the app has never
had stops that function before it deploys.

## Check what the function runs with

A function's deploy ends with a line showing what the platform applies to it,
defaults included, for example
`Runs with 256 MB · 30 s timeout · pauses between requests · parks after 30 s idle`.
The same values are in `effective_limits` on the app's API response
(`request_budget_ms`, `idle_timeout_s`, `pause`).

## Related

- [Declare a function's settings in its handler file](functions-config-in-code.md)
- [Per-function settings](functions.md#per-function-settings)
- [Plans and limits](plans.md)
