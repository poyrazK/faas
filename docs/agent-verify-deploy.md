# Check that an agent's deploy works

A deployment that reaches ready has started and passed its health check. That
doesn't prove the app answers correctly. Have the agent check both, with the
exact deployment it created, before it reports success.

## Find the deployment ID

A standalone deploy receipt includes the deployment `id`, its `status` and the
`app_url`. A project deploy lists each accepted `deployment_id` in `builds`.

With `--no-wait`, the deploy returns as soon as Gregale accepts it. Use the
accepted UUID to wait for readiness, then verify the application response.

## Verify an application response

```sh
gregale --non-interactive --json release verify DEPLOYMENT_UUID --app my-api --path /
```

`release verify` sends a GET to that exact deployment, on any plan, including
private and internal apps.

- Only an application 2xx sets `verified: true`. A non-2xx exits 1.
- `public_access_verified` stays false: this is an owner-authorized check, not
  a request from the public internet.
- Account credentials are not forwarded to the app, so its own
  authentication still applies.
- For a named environment, the CLI looks up `--project-id` and
  `--environment-id` from the app's project when you leave them out.
- Interrupting the check exits 130.

To check the body too, pass the whole expected JSON response:

```sh
gregale --non-interactive --json release verify DEPLOYMENT_UUID --app my-api --path /health --expect-json '{"status":"ok"}'
```

Read `http_2xx` and `content_check` separately: a healthy HTTP response with
unexpected JSON is not verified. Key order and whitespace don't matter; extra
fields and different number formats do. A truncated body can't pass. Without
`--expect-json` the check looks at the status only.

## Wait for the full rollout

A response check can pass while a canary is still running. When the agent
needs the new deployment to serve 100% of traffic, wait for the rollout too:

```sh
gregale release wait DEPLOYMENT_UUID --rollout
```

## When the deploy timed out or failed midway

If the receipt says `timed_out: true`, run its `resume_command` when it has
one.

After a temporary failure (exit code 3), the server may already have accepted
the deploy. Look at the existing deployment before submitting another build:

```sh
gregale release get DEPLOYMENT_UUID --app my-api
```

## Related

- [Run the Gregale CLI from a coding agent](agent-cli.md)
- [Deploys](deploys.md)
- [Use Gregale from coding agents](agents.md)
