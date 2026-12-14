# Call one function from another

Functions in one project can call each other by name. A deploy binds every
function to its siblings, so the calls stay on the private network and never
cross the public internet. The platform authorizes each call by the calling
VM, wakes a parked callee, and passes along the request's deadline and
release.

## Make a call

```js
// functions/web/handler.js
import { functions } from '@gregale/sdk-node/functions/runtime';

export default async function handler(event) {
  const user = await functions.users.call({ email: 'a@example.com' });
  const sent = await functions['billing-api'].send({ user: user.id });
  return { body: { user, invocation: sent.invocationId } };
}
```

In Python, use `from gregale.functions_runtime import functions` and
`await functions.users.call(...)`, or `call_sync` and `send_sync` in a
synchronous handler.

- `call(input)` POSTs the input as JSON and returns the parsed output. If the
  callee answers with an error status, it raises `FunctionCallError`, which
  carries the problem's `code`.
- `send(input)` enqueues a durable async invocation of the callee and returns
  its id at once. The callee runs it with the same retries and dead letters as
  any async invocation, and `gregale invocation get <id>` shows it. A send
  from staging runs on the callee's staging release.

## Reach apps outside the project

Siblings are bound automatically. For any other app of your account, list its
slug under `calls:`:

```yaml
functions:
  - name: web
    root: functions/web
    runtime: node24
    calls: [billing-api]
```

## Wait for a result, or get told when it finishes

The invocation a send returns has `wait()` and `status()`. `wait()`
long-polls until the callee finishes and returns its output. It raises
`FunctionCallError` with code `function_invocation_failed` when the
invocation failed for good, and `function_invocation_pending` when your
timeout passes first. Only the function that sent an invocation can read it.

To be called back instead, pass `send(input, { onComplete: 'name' })` (Python
`on_complete="name"`). The platform calls that function, or `'self'`, when
the invocation finishes; the target must be one this function may call. It
receives a `POST /` with the header `X-Gregale-Invocation-Completion: <id>` and
the body `{invocation_id, app_id, status, outcome, attempts, result | error}`,
where `status` is `succeeded` or the failure outcome. The completion is an
async invocation with its own retries. Gregale removes that header from public
requests, so a request that has it is a real completion.

## Call from Go

```go
import "github.com/gregale-dev/gregale-go/functions"

user, err := functions.Call[UserInput, User](ctx, "users", UserInput{Email: "a@example.com"})
sent, err := functions.Send(ctx, "billing-api", Charge{User: user.ID},
	functions.WithOnComplete("self"))
var receipt Receipt
err = sent.Wait(ctx, &receipt) // ctx's deadline bounds the wait
```

A callee's error comes back as `*functions.Error` with its `Code`.

## Check input and generate typed clients

Give a function JSON Schemas for what it takes and returns:

```yaml
functions:
  - name: users
    root: functions/users
    runtime: node24
    input:
      type: object
      required: [email]
      properties:
        email: {type: string}
    output: schemas/user.json   # a .json file inside the function's root
```

The callee checks each call's body against its `input` before the handler
runs, and answers 422 `function_input_invalid` naming the field at fault.
Only calls from the Gregale function clients are checked; browsers, webhooks
and other service calls never are.

`gregale function types` writes each function's typed client into its root:
`gregale-functions.d.ts` for Node, `gregale_functions.py` for Python and
`gregale_functions.go` for Go. Each covers the functions that function may
call, typed from their schemas; siblings without a schema and `calls:` apps
get unknown (`Any`) types. In Python, import `functions` from
`gregale_functions` instead of the SDK to get the types. The Go file declares
a struct per schema and a method pair per callee (`functions.Users(ctx, in)`
and `functions.SendUsers(ctx, in)`).

`gregale deploy` refreshes files that already exist when a schema changed. In
CI, `gregale function types --check` fails without writing anything when a
file is out of date.

## Try calls locally

`gregale dev --local` runs the same calls between the functions it serves:
`call()` reaches the local sibling, `send()` answers at once and runs the call
in the background, and `wait()`, `status()` and completions work between local
functions. The callee checks its `input` schema as it does when deployed, and
out-of-date type files are refreshed. `calls:` apps are not served locally.

## Related

- [Run a function as a durable workflow](functions-durable-workflow.md)
- [Call another function](functions.md#call-another-function)
