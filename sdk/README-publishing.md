# SDK publishing

Status: **`@gregale/data` is the only Gregale SDK on a public registry**
(npm, 0.1.1). The license is decided (Apache-2.0, 2026-10-29; see
[Licensing](#licensing)). `release.yml` also has publish jobs for
`@gregale/sdk-node` and `gregale-sdk`, off until their repository variables
are set (see [Node](#node) and [Python](#python)). The Go module is tagged on
gregale-go (`v0.1.0`, see [Go](#go)).

The Go, Node and Python SDKs are published as source to public repositories in
the `gregale-dev` org ([ADR-20261112110000](../docs/adr/20261112110000-sdk-public-repositories.md)):
[gregale-go](https://github.com/gregale-dev/gregale-go),
[gregale-js](https://github.com/gregale-dev/gregale-js) (`packages/sdk-node`)
and [gregale-python](https://github.com/gregale-dev/gregale-python). This
repository stays the source of truth: the `sdk-mirror` workflow runs
`scripts/sdk_mirror.py` on every merge that touches `sdk/go`, `sdk/node`,
`sdk/python` or `sdk/mirror*`, and commits the result with an
`Upstream-Commit:` trailer. Never commit to those repositories directly; the
next sync overwrites it. Packages missing from `sdk/mirror.json` (Auth, Data,
the sandbox packages, Swift, Kotlin) stay here until they launch.

The workflow pushes as the gregale-dev "SDK mirror" GitHub App (Contents
read/write, installed on the SDK repositories only). Its client ID is the
repository variable `SDK_MIRROR_APP_CLIENT_ID` and its private key the secret
`SDK_MIRROR_APP_PRIVATE_KEY`; each job mints a token for its one repository.
To publish a new repository, add it to `sdk/mirror.json` and the workflow
matrix, create the empty public repository, add it to the App's installation,
and run the workflow. Check a tree locally with:

```sh
python3 scripts/sdk_mirror.py check
python3 scripts/sdk_mirror.py build --repo gregale-go --out /tmp/gregale-go
```

| Language | Install name | Import as | Registry state |
|---|---|---|---|
| Go | `github.com/gregale-dev/gregale-go` | `faas` | tagged; `v0.1.0` on the Go module proxy |
| Node | `@gregale/sdk-node` | `@gregale/sdk-node` | not published; release job off until `PUBLISH_SDK_NODE=true` |
| Data API | `@gregale/data` | `@gregale/data` | published (0.1.1); release job enabled (see [Data API SDK](#data-api-sdk)) |
| Application Auth | `@gregale/auth` | `@gregale/auth` | source package in `sdk/auth`; not published |
| Analytics for web pages | `@gregale/analytics-browser` | `@gregale/analytics-browser` | source package in `sdk/analytics-browser`; not published; release job off until `PUBLISH_ANALYTICS_BROWSER=true` |
| Issues for web pages | `@gregale/issues-browser` | `@gregale/issues-browser` | source package in `sdk/issues-browser`; not published; release job off until `PUBLISH_ISSUES_BROWSER=true` |
| Python | `gregale-sdk` | `gregale` (deprecated alias `faas_sdk`) | PyPI project unregistered; release job off until `PUBLISH_SDK_PYTHON=true` |

## What was broken

Every documented install path failed:

- **Node** — `package.json` name was `gregale` + `/skd-node`: a typo (`skd`),
  and npm rejects it outright because an unscoped name may not contain a
  slash. `"private": true` also blocked publishing, contradicting the
  `publishConfig` and `prepublishOnly` in the same file. The documented
  install `npm install github:poyrazK/faas#v0.1.0` cannot work either: npm has
  no support for installing from a subdirectory of a repo, the monorepo root
  has no `package.json`, and `dist/` is gitignored. The README's own quick
  start imported the invalid name.
- **Go** — `go.mod` declared `github.com/poyrazK/faas-go` and the README said
  `go get github.com/poyrazK/faas-go`. That repository does not exist (404).
- **Python** — distribution name was `gregale`, which is generic and, worse,
  collides with a **real, unrelated PyPI package**: `faas-sdk` v1.0.1 is owned
  by Sonra Intelligence Ltd. A customer following the SDK's own name would
  have installed another company's code.

## Licensing

Decided 2026-10-29: the client SDKs are licensed under the **Apache License
2.0**, while the platform stays proprietary (the root `LICENSE` names the
exception). `sdk/node`, `sdk/python`, `sdk/go`, `sdk/data`, `sdk/auth` and `sdk/issues-browser` each
carry the license text in `LICENSE`; the npm packages declare `Apache-2.0` with
`publishConfig.access: "public"`, and the Python project declares `Apache-2.0`.
The Kotlin and Swift sources are not packaged and keep the root license.

The Node and Python publish jobs stay off until a maintainer sets their
variables, because a public npm/PyPI publish is effectively irreversible:
npm's unpublish window is 72 hours and PyPI does not allow re-uploading a
version at all. Name squatting is permanent.

## Go

The module lives at the root of `gregale-dev/gregale-go`, so versions are
plain tags there. Tag the mirror commit whose `Upstream-Commit:` trailer is the
release you want:

```sh
git clone https://github.com/gregale-dev/gregale-go && cd gregale-go
git tag v0.1.0 <mirror-commit>
git push origin v0.1.0
```

Then `go get github.com/gregale-dev/gregale-go@v0.1.0` resolves via the module
proxy. Nothing else is required — no registry account, no secrets. Go is the
only one of the three that needs no external setup. A Go tag is permanent
once the proxy has seen it: never move or delete one, and ship changes as a
new version.

`v0.1.0` (2026-11-29) tags mirror commit `d2e77999c306`
(`Upstream-Commit: ba3f308a9c4d`). `sdk/go`, `sdk/mirror`, `sdk/mirror.json`
and `scripts/sdk_mirror.py` are unchanged from that commit to `v0.1.18-rc.387`,
so it is the Go SDK as released in rc.387.

Verify a tag before announcing it:

```sh
GOPROXY=proxy.golang.org go list -m github.com/gregale-dev/gregale-go@v0.1.0
```

## Versions

The Node and Python SDKs do not need a version bump before a release.
`scripts/sdk_release.py` picks each version from its registry:

- If the source version is newer than every published one, it is used as it is.
  Set it in `sdk/node/package.json` and `package-lock.json`, or in
  `sdk/python/pyproject.toml`, `gregale/__init__.py` and `scripts/gen.py`, to
  ship a minor or major version.
- Otherwise the SDK is built as the newest published version. The same bytes
  mean nothing changed, and nothing is published.
- Different bytes are published as the next patch version.

So the version in the source, and in `gregale-js` and `gregale-python` on
GitHub, can be older than the newest one on npm and PyPI. The registry is the
authority. Rerunning an older release tag publishes nothing, and
neither does a tag that is not `vX.Y.Z` or `vX.Y.Z-rc.N`.

`@gregale/data` and `@gregale/auth` still need a bump: the CLI and the auth
helper pin their versions.

## Node

`release.yml` has a `publish-sdk-node` job. It runs on release tags only while
the repository variable `PUBLISH_SDK_NODE` is `true`. It uses the existing
`NPM_TOKEN` secret, which must be allowed to publish new packages in the
`@gregale` scope (the scope already holds `@gregale/cli-*` and
`@gregale/data`). On each release tag it:

1. builds the gregale-js public tree with `scripts/sdk_mirror.py`, so the
   README on npmjs.com has the same absolute links as the public repository;
2. runs `scripts/sdk_release.py`, which picks the version (see
   [Versions](#versions)), builds the tarball, installs it into an independent
   consumer and exercises it against `fakeapid`
   (`scripts/sdk_install_check.py`);
3. publishes that verified tarball, unless npm already has the same bytes.

Do not publish from a developer machine: `npm publish` in `sdk/node` would
ship the monorepo README, whose relative links break on npmjs.com.

## Data API SDK

`release.yml` has a `publish-data-sdk` job for `@gregale/data`. It runs on release
tags by default; set `PUBLISH_DATA_SDK=false` to pause publication. Configure the
existing `NPM_TOKEN` repository secret before releasing. On each release tag it:

1. installs the locked dependencies without lifecycle scripts and runs
   `npm test` (build, declaration and type tests, unit tests);
2. checks the packed files, including the live-read module (`dist/live`)
   behind `@gregale/data/live` and `@gregale/data/live/react`;
3. publishes the version in `sdk/data/package.json` unless the registry already
   has the exact package integrity. Reusing a version with different bytes fails
   the release and requires a version bump.

`publishConfig.access` is `public` (Apache-2.0, see [Licensing](#licensing)).
The `@gregale` scope already holds the CLI's `@gregale/cli-*` packages, so no
registration step remains.

## Browser analytics SDK

`release.yml` has a `publish-analytics-browser` job for
`@gregale/analytics-browser`, off until the repository variable
`PUBLISH_ANALYTICS_BROWSER` is `true`. It works like the Auth job below: it
builds, tests and checks the package, and publishes the version in
`sdk/analytics-browser/package.json` unless the registry already has it.
`docs/flags.md` keeps showing the paste-in snippets until the first version is
published; then point it at the package. Publish only once production runs a
release that accepts `sent_at` on `POST /v1/events`: an older API refuses the
SDK's batches.

## Browser errors SDK

`release.yml` has a `publish-issues-browser` job for `@gregale/issues-browser`,
off until the repository variable `PUBLISH_ISSUES_BROWSER` is `true`. It works
like the Auth job below. The package also holds `dist/script.js`, the file
behind the script tag.

## Application Auth SDK

`release.yml` has a `publish-auth-sdk` job for `@gregale/auth`, the client
`gregale auth init` adds to projects (`^0.1.0`) and its plain-HTML helper loads
from `esm.sh/@gregale/auth@0.1.0`. Until it is published those installs fail.
It is off until the repository variable `PUBLISH_AUTH_SDK` is `true`, and uses
the same `NPM_TOKEN` secret. On each release tag it:

1. installs the locked dependencies without lifecycle scripts and runs
   `npm test` (build, declarations, unit tests);
2. checks that the package holds `dist` (the root, `/server` and `/react`
   entry points), the README and the LICENSE, and no sources or tests;
3. publishes the version in `sdk/auth/package.json` unless the registry already
   has the exact package integrity. Reusing a version with different bytes fails
   the release and requires a version bump.

The Python client ships in `gregale-sdk[auth]` with the Python SDK
(`PUBLISH_SDK_PYTHON`).

The generated Python and Go clients (`gregale data-api types --language`) are
not packages: the CLI renders them into each project.

## Python

`release.yml` has a `publish-sdk-python` job. It runs on release tags only
while the repository variable `PUBLISH_SDK_PYTHON` is `true`, and publishes
with PyPI trusted publishing (OIDC), so no API token is stored. One-time setup
on PyPI, by the account that will own the project: add a pending publisher for
project `gregale-sdk`, owner `poyrazK`, repository `faas`, workflow
`release.yml`, environment `pypi`. The first successful run creates the
project. A pending publisher does not reserve the name; publish soon after
creating it.

On each release tag the job builds the gregale-python public tree, runs
`scripts/sdk_release.py` (version choice, wheel build, install into a fresh
virtual environment, exercise against `fakeapid`), then uploads that verified
wheel with PyPI attestations. The wheel build is byte-reproducible: if PyPI
already has the same wheel digest, the job publishes nothing.

Do **not** publish as `faas-sdk` or `faas_sdk`. That name resolves to Sonra
Intelligence Ltd's package and shipping under it would be a supply-chain
confusion hazard for customers.

#4262 (2026-10-06) put the distribution name back to `gregale`, and the
customer docs then told users to `pip install 'faas_sdk[auth]'`, which
installs Sonra's package (Hunt 13 H13-4). `tests/test_packaging.py` now pins
`gregale-sdk`. Until `gregale-sdk` is registered on PyPI, anyone can claim
that name too, so customer docs install only from the repository
([docs/sdks.md](../docs/sdks.md)), never by bare name.

## Sandbox SDKs

The E2B-compatible clients and the framework adapters are eleven packages at one
version, `sdk/SANDBOX_SDK_VERSION`:

- **npm:** `@gregale/sandbox-e2b`, `@gregale/agents-sandbox`,
  `@gregale/deepagents-sandbox`, `@gregale/mastra-sandbox`,
  `@gregale/acp-sandbox`.
- **PyPI:** `gregale-sandbox-e2b`, `openai-agents-gregale`,
  `langchain-gregale`, `acp-gregale`, `harbor-gregale`,
  `verifiers-gregale`.

While the repository variable `PUBLISH_SANDBOX_SDKS` is `true`, each release
tag packs them, installs the files in a clean project and imports every
package, then publishes the versions the registries do not have. A version
already published is left alone, so set a new `sdk/SANDBOX_SDK_VERSION` (and
the eleven packages' versions, which `scripts/sandbox_sdk_pack.py check`
compares) to ship a change.

First publication, in this order:

1. Owner: on PyPI, add six pending publishers. Each has owner `poyrazK`,
   repository `faas`, workflow `release.yml`, the project name above, and the
   environment `pypi-<project>`, for example `pypi-harbor-gregale`.
2. Owner: confirm `NPM_TOKEN` can publish new packages in the `@gregale` scope.
3. Run `make sandbox-sdk-pack LIVE=1` with a `GREGALE_API_KEY`: every adapter
   against real sessions, from the packed files.
4. Set `PUBLISH_SANDBOX_SDKS` to `true`, then cut the release tag soon after:
   a pending publisher does not reserve its name.
5. Check all ten pages. Only then change the install commands in
   `docs/sandbox-beta.md` from the CLI download to the registry names.

## First registry publication

The install instructions must change in the same release that first
publishes, never before: a README that says `pip install gregale-sdk` while
the name is unclaimed points customers at whoever claims it.

1. Owner: confirm `NPM_TOKEN` can publish `@gregale/sdk-node`, and add the
   PyPI pending publisher above.
2. Merge one pull request that switches the install lines in
   `sdk/node/README.md`, `sdk/python/README.md` and `docs/sdks.md` to the
   registry names, then tag the release right after it.
3. Set `PUBLISH_SDK_NODE` and `PUBLISH_SDK_PYTHON` to `true` before pushing
   that tag.
4. Check `npm view @gregale/sdk-node` and
   `https://pypi.org/project/gregale-sdk/` show the release version and the
   rewritten README.

The install lines already name the registry packages on `main` (#8702). Until
the first publishing release tag runs, `npm install @gregale/sdk-node` and
`pip install gregale-sdk` fail: tag right after that merge, and do not let the
docs site pick up `main` before the packages exist.

## Local install (works today, no registry)

The customer-facing install page is [docs/sdks.md](../docs/sdks.md). The
paths customers can use right now:

- Node — `npm pack` a tarball, then `npm install /path/to/tarball.tgz`
- Python — `poetry build -f wheel`, then `pip install dist/*.whl`
- Go — `go get github.com/gregale-dev/gregale-go@v0.1.0` (or `@latest`) through the Go module proxy

## Consumer installation gate

`sdk-mirror` now builds and installs each exported SDK into an independent
consumer before pushing the public tree. It runs the first-request code from
that tree's README, a typed application read, and the SDK's typed not-found
error against the existing `fakeapid` fixture. Node additionally type-checks
its consumer and imports public browser/workflow subpaths; Python checks its
workflow import and wheel's `py.typed` marker. No live account is used.

Successful runs retain `sdk-install-gregale-js` (npm tarball and report),
`sdk-install-gregale-python` (wheel and report), and `sdk-install-gregale-go`
(report only). `sdk-install.json` records each package's identity, checks and
artifact SHA-256. Install a verified artifact in another project with
`npm install /path/to/package.tgz` or
`python -m pip install /path/to/package.whl`. These artifacts are available to
maintainers with workflow access; this does not publish a registry version.

Run the same gate locally with new or empty output directories:

```sh
python3 scripts/sdk_mirror.py build --repo gregale-js --out /tmp/gregale-js-tree
python3 scripts/sdk_install_check.py --repo gregale-js \
  --tree /tmp/gregale-js-tree --out /tmp/gregale-js-install
```

Repeat with `gregale-go` or `gregale-python`. All checks require Go for the
fixture, plus Node/npm or Python/pip/venv for that language. See
[installation checks](install-tests/README.md) for requirements and scope.
