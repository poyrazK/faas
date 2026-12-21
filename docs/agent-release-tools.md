# Verify and promote a staged deployment

A [staged deployment](agent-app-changes.md) can be live with zero traffic.
The six hosted release tools let an agent inspect that deployment, request
an application check and ask the owner to switch traffic.

## Enable release tools

Set these three switches on the API server that hosts the agent service.

```sh
FAAS_AGENT_OBSERVABILITY=1
FAAS_AGENT_APP_CHANGES=1
FAAS_AGENT_RELEASES=1
```

The release switch defaults to off. Check the `releases` group in
[tool discovery](agent-tool-operations.md). The server needs reviewed
traffic and promotion receipt storage. Configure the gateway control
endpoint for response checks.

Use a personal, account-level agent key carrying `apps:read` and
`deploy:write`. Use a live callback that accepts `tool_result`. The optional
`app` defaults to the inbox app. A named app must be in the same account
and organization. This workflow covers active standalone personal apps in
the default scope. Probes and promotions are for request apps.

## Inspect the candidate

1. Call `gregale_list_deployments` with `{"app":"checkout"}`. Each page
   examines eight recent entries. Pass the returned `next_offset` as
   `offset` to inspect older ones. New deployments can shift page boundaries.
2. Call `gregale_get_deployment` with the exact ID from the staging receipt
   or list. Read `status`, `live`, `materialized`, `rollout` and
   `traffic_percent`. A live, materialized deployment has a runtime image.
   This read does not wake it or test its HTTP response.
3. For a failed build, use [release diagnostics](agent-incident-response.md).
   Keep the same deployment ID throughout the investigation.

## Check the application

Call `gregale_request_response_check` with a safe GET path. For example,

```json
{"app":"checkout","deployment_id":"0c499ae2-813a-4e22-9e56-17800fca5c40","path":"/ready"}
```

Show the owner the returned `review_url`. After approval, call the same
tool with the same arguments and the returned `approval_id`. Use a fresh
RAP call ID for each step and keep the same key, thread and callback.
One approval allows one GET, which can wake the app. Choose a public path
of at most 96 ASCII characters with no secrets, query, fragment, traversal
or encoded segments. The approval displays the path.

Read `http_status` and `http_2xx` on a `checked` result. Even a failed
application response can produce a successful tool call. The gateway
targets the exact deployment without forwarding account credentials.
Response bodies, headers and instance identities stay out of the inbox.
`public_access_verified` is always false. The check does not satisfy
separate mandatory release gates. Investigate failures before promotion.
Results are ephemeral. A lost response or replay after consumption returns
`unknown` and never sends a second GET.

## Move traffic with a separate approval

1. Call `gregale_plan_promotion` with `app` and `deployment_id`. The latest
   deployment must be live, materialized and at zero traffic. A single
   predecessor must serve 100%, or the app must have no serving deployment.
   The owner needs verified email and a plan
   with traffic splitting. The plan checks release holds, approvals,
   freezes and applicable binding rules without changing traffic.
2. Check the candidate and predecessor in the summary. An empty
   `previous_deployment_id` requires the app to remain without a serving
   deployment until the traffic change. Call
   `gregale_request_promotion` with the same arguments plus `review_id`.
   Send the returned `review_url` to the owner. This approval authorizes
   moving **100% of production traffic** to the candidate.
3. After approval, repeat the request using a new RAP call ID and include
   `approval_id`. Gregale reconstructs the plan and conditionally applies
   it through the native traffic API. If a guard blocks the request, inspect
   the blocker and plan again. A pending or denied approval cannot execute.
4. Save the `attempt_id`. Call `gregale_get_promotion` with `app` and
   `attempt_id` to recover the receipt. If the original reply was lost,
   resume with the same approval. A consumed approval can only read the
   receipt. Reconcile an `unknown` outcome before requesting any new action.
5. An `accepted` receipt records a past traffic change. Inspect current
   weights with `gregale_get_deployment`. When the separate recovery tools
   are enabled, [verify serving health](agent-incident-response.md) with
   `gregale_verify_release`. Check application behavior separately.
