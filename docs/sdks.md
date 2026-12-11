# Install the SDKs

For private live progress on typed Jobs and file pipelines, see
[live job views](sdk-live-jobs.md) and the
[CSV application example](../examples/sdk-csv-jobs/README.md#browser-file-imports-preview).

Gregale's application SDKs (code-first workflows, realtime, operations,
feature flags) are published on npm, PyPI and the Go module proxy under the
names below. A package under a similar name on a public registry is not
Gregale's.

| Language | Install | Import | Source |
|---|---|---|---|
| Go | `go get github.com/gregale-dev/gregale-go` | `faas "github.com/gregale-dev/gregale-go"` | [gregale-dev/gregale-go](https://github.com/gregale-dev/gregale-go) |
| Python | `pip install gregale-sdk` | `gregale` | [gregale-dev/gregale-python](https://github.com/gregale-dev/gregale-python) |
| Node | `npm install @gregale/sdk-node` | `@gregale/sdk-node` | [gregale-dev/gregale-js](https://github.com/gregale-dev/gregale-js) |

> **Python: do not run `pip install faas_sdk` or `pip install faas-sdk`.**
> That name on PyPI belongs to an unrelated company's package. Gregale's
> Python SDK is distributed as `gregale-sdk` and imported as `gregale`.

## Go

```sh
go get github.com/gregale-dev/gregale-go@latest
```

`@latest` resolves the newest release tag, and `go get` writes that exact
version to `go.mod` and `go.sum`. Pin one with `@v0.1.0`; versions are listed
on [pkg.go.dev](https://pkg.go.dev/github.com/gregale-dev/gregale-go?tab=versions).

```go
import faas "github.com/gregale-dev/gregale-go"
```

## Python

```sh
pip install gregale-sdk
```

Optional extras:

```sh
pip install 'gregale-sdk[realtime]'   # realtime channels (websockets)
pip install 'gregale-sdk[auth]'       # application Auth token checks
```

Pin a version in `requirements.txt` or `pyproject.toml` (for example
`gregale-sdk==0.1.0`) so a rebuild installs the same SDK. Versions are listed
on [PyPI](https://pypi.org/project/gregale-sdk/#history). Import the package
as `gregale`:

```python
from gregale.workflows import serve_workflows, workflow
```

Code written before the first PyPI release imports `faas_sdk`. That name
still works: it is a deprecated alias that resolves to the same `gregale`
modules at run time. Type checkers (mypy, pyright) only see its top-level
names, so a type-checked project should change its imports to `gregale`.

## Node

```sh
npm install @gregale/sdk-node
```

Commit the updated `package-lock.json` so a deploy installs the same SDK.
Versions are listed on [npm](https://www.npmjs.com/package/@gregale/sdk-node?activeTab=versions).
Import it as `@gregale/sdk-node`:

```js
import { defineWorkflow, serveWorkflows } from '@gregale/sdk-node/workflows';
```

Projects that vendored a tarball at `packages/gregale-sdk.tgz` (the earlier
install path, still used by some `gregale init` starters) keep working;
replace the `file:` dependency with the registry version to upgrade.

For control-plane API calls, use an independent client per account or agent:

```ts
import { createClient } from '@gregale/sdk-node';

const client = createClient('https://api.example.com', {
  token: process.env.GREGALE_API_KEY,
});
const app = await client.apps.getApp({ slug: 'hello' });
```

The client owns its configuration and transport without changing global fetch.
Existing `FaaSClient` and static services remain available for migration. See
the [Node migration guide](../sdk/node/README.md#independent-clients-and-migration)
for concurrent clients, token rotation, preview APIs, and helper limitations.

## First request and installation verification

After installation, follow the first-request example for your language:
[Go](https://github.com/gregale-dev/gregale-go#quick-start),
[Node](https://github.com/gregale-dev/gregale-js/tree/main/packages/sdk-node#first-request),
or [Python](https://github.com/gregale-dev/gregale-python#usage). Give the program
your existing credential through `GREGALE_TOKEN`; the account/app examples only
read existing resources. `GREGALE_API_URL` optionally selects another API endpoint.

Before updating a public SDK repository, Gregale CI builds its public tree and
runs the README example and typed application/error checks from an independent
consumer. Node is installed from its packed tarball, Python from a wheel in a
fresh virtual environment, and Go from the exported source in a separate
module. This verifies installation without needing a Gregale account; it does
not verify registry publication or deployment availability.

Maintainers with access to the platform's `sdk-mirror` workflow can download its
verified Node tarball or Python wheel, together with a SHA-256 report. See
[SDK publishing](../sdk/README-publishing.md#consumer-installation-gate) for
artifact names and local verification commands.
