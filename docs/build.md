# Builds and framework detection

`gregale deploy` inspects the source tree and selects a versioned framework
profile. Common inputs include Node (`package.json`), Python (`requirements.txt`
or `pyproject.toml`), Go (`go.mod`), and a `Dockerfile`. The inferred profile
records the package manager, start command, port, and health path in the
deployment receipt.

Go apps compile with the Go release named by the `go` line in `go.mod`;
Go functions always compile with Gregale's patched Go release. See
[Go toolchain](runtimes/go124.md#go-toolchain) for how to move an existing
Go deployment onto a release that still gets security fixes.

Inspect the decision without changing remote state:

```bash
gregale deploy --dry-run
gregale scan --explain
```

If detection cannot find a runnable profile, add an explicit Dockerfile or a
small `gregale.yaml` hosting override. Services must bind `0.0.0.0` and honor
`$PORT`; localhost-only binds and development servers are rejected before
upload where possible.

Build failures are classified as user, dependency, resource, timeout, or
platform failures. The CLI prints the failing stage and one next action. Use
`gregale release list`, `gregale release get ID`, and `gregale logs APP` to
inspect the retained evidence.

Node source builds can automatically collect source maps from the final built
image. Add `gregale.issue-source-maps.json` at the selected workload root:

```json
{"version": 1, "directory": "/app/dist"}
```

Configure the bundler to emit flat Source Map v3 files in that final directory,
then deploy normally. The build publishes sanitized maps before it can become
ready. See [automatic build source maps](issues-reference.md#publish-source-maps-from-node-builds)
for limits, supported paths and rollout requirements.

## Limits

What is uploaded, the source size limits and the accept-time checks are on
[Deploy from source](deploys.md#what-gets-uploaded). Builds and their output
have these limits on every plan unless noted.

### Memory

Each build runs in its own microVM with 2 vCPU and 2048 MB. A build that runs
out of memory fails with a resource failure; reduce parallelism (for example
`NODE_OPTIONS=--max-old-space-size=1536` or fewer bundler workers) or move
heavy steps to CI and deploy the result.

### Timeout

A build has 15 minutes. A build still waiting for a builder after 6 hours
fails with `deployment_queue_timeout`; deploy again.

### App layer

The built application layer, everything the image adds on top of the
runtime base, is capped by plan: 256 MB on Free, 512 MB on Hobby, 1 GB on
Pro and 2 GB on Scale. Use a multi-stage Dockerfile, prune development
dependencies, or exclude build inputs from the final stage to fit.

A deployment over the cap fails with `app_layer_too_large`. When the
built image is over, the failure says how much the build needs and lists
the five largest parts of the layer: dependencies by package name, such as
`@prisma/engines 112 MB`, and other files by top-level directory, such as
`app/.next`. It also names the smallest plan that holds the build. An image
whose layers unpack to far more than the cap stops while unpacking, before
it can be measured, and gets the general advice only.

A Node app built from source on Node 24 runs on the shared Node runtime,
and its layer holds only `/app`, when its start command is a plain command
such as `node server.js`, or npm, pnpm or yarn running one `package.json`
script: `start`, `run <name>`, or pnpm's and yarn's `<name>`. The script
runs as written, without the package manager, so it must not:

- have `pre` or `post` scripts, or take extra arguments;
- call `npm`, `npx`, `pnpm`, `yarn` or `corepack`, or a script runner such
  as `npm-run-all`, `run-p` or `concurrently`, itself or through a script
  it runs.

Yarn Plug'n'Play installs need yarn to run; set `nodeLinker: node-modules`
in `.yarnrc.yml`. Any other app also carries Node and its package manager
in its layer. Next.js, Nuxt and Bun apps have their own rules: see
[Deploy Next.js](deploy-nextjs.md), [Deploy Nuxt](deploy-nuxt.md) and
[Deploy Bun](deploy-bun.md).

#### Only the dependencies the app loads

A Node app built from source on Node 24 ships only the `node_modules` files
its start command and its release command load. After the build, Gregale
traces the files those commands load, the way Next.js traces its standalone
server, and the app layer keeps those files, the native packages they need
for Linux, and everything outside `node_modules` (your sources, the build
output, `public/`, migrations). Build tools, type packages, test tools and
dependencies the server never loads stay out, so the layer, and the
snapshot every wake restores, is often a tenth of the installed size.

The build log says what was traced:

```
Node dependency trace: the app loads 19 MB of its 147 MB of node_modules (439 paths), traced from "npm run start"
```

Next.js apps that ship a standalone server, Nuxt apps that ship their Nitro
output, Bun apps and Yarn Plug'n'Play installs are not traced. A start or
release command the build cannot read as plain words (a pipe, a redirect,
quotes, `node -e`) ships all of `node_modules`, and the build log says why.

A module the app loads by a name built at runtime, for example a plugin
system that reads package names from a config file, can be missed. The app
then fails on start with `Cannot find module`, and `gregale deploy` names
the module. To ship all of `node_modules`, set this in `gregale.yaml`:

```yaml
trace_dependencies: false
```

Commands you run with `gregale app exec` use the same app layer: one that
needs a package the server never loads needs `trace_dependencies: false`
too.
