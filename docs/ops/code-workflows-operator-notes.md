# Code workflows: operator notes

Contributor checks behind the customer [code workflows page](../code-workflows.md).
They live here so that page can be published.

## Check SDK and worker interoperability locally

With Node 24 or later, the built Node SDK, and `DATABASE_URL` pointing to
a disposable PostgreSQL test database, run this from the repository root.

```sh
go test -tags=sandbox_node -count=1 -v ./pkg/state/agents -run '^TestNodeSandboxToolWorkflow$'
```

If the SDK was built elsewhere, set `GREGALE_WORKFLOW_TEST_SDK` to the absolute
path of its `dist/workflows.js`. Check that both subtests run. The PostgreSQL
test helper skips tests when the database is unavailable.

A fresh Node process handles each invocation. The test validates the journal
with the Go protocol, runs the job worker against PostgreSQL and waits for
a verified job receipt. The second case marks the parent failed during a
fixed local command and checks that the worker requests shutdown and
leaves the parent stopped. It uses a fixture model, repository and compute
transport. Verify the public cancellation route, guest teardown, GitHub
checkout and model billing separately on an enabled deployment.
