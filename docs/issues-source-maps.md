# Show original source in Node stack traces

When your Node app ships a bundled or minified build, its stack traces point at
lines such as `/app/dist/index.js:1:495`. Source maps let
[Gregale Issues](issues.md) show the original file and function instead, such as
`/app/src/index.ts` and `chargeCard`, and group the failure by that original
location.

Source maps work with the `failure-site-v1` and `cause-chain-v1` grouping
strategies, so they work with the Node reporter's default. With `legacy` the
reporter refuses source-map options at startup. See [Control how errors group](issues-grouping.md).

## Pick where the mapping happens

| Your setup | Use |
|---|---|
| The SDK reporter runs inside your app | [Load maps in the reporter](#load-maps-in-the-reporter) |
| You report over REST or OpenTelemetry, or want Gregale to map frames | [Publish maps to the deployment](#publish-maps-to-the-deployment) |
| Gregale builds your Node app from source | [Publish maps from the Gregale build](#publish-maps-from-the-gregale-build) |
| You deploy prebuilt bundles from a tarball | [Publish maps while deploying](#publish-maps-while-deploying) |

Every path needs flat Source Map v3 files next to your bundles. Inline maps,
indexed maps and remote map URLs aren't supported, and Gregale never fetches a
map URL.

## Build a source-map manifest

After your bundler writes the bundles and `.map` files, scan the output
directory with the command that ships with `@gregale/sdk-node`:

```sh
npx gregale-issue-source-maps dist dist/.gregale-issue-maps.json --replace
```

It prints the number of maps it found, for example
`Issue source-map manifest written (1 maps)`. Zero maps means nothing will be
mapped. The manifest records each bundle's SHA-256, so it only matches the exact
bundles it was built from. `node_modules`, `.git` and symlinks are skipped.
`--replace` lets a repeated build overwrite the manifest.

## Load maps in the reporter

Ship the manifest with the bundles and point the reporter at it:

```ts
import { createIssueReporter } from '@gregale/sdk-node/preview';

const issues = createIssueReporter({
  baseURL: process.env.GREGALE_API_URL!,
  app: 'exports',
  groupingStrategy: 'cause-chain-v1',
  sourceMapManifest: {
    file: '/app/dist/.gregale-issue-maps.json',
    directory: '/app/dist',
  },
});
```

`directory` is where the scanned directory lives in the running app. At startup
the reporter checks every bundle's digest; a missing or changed bundle stops it
from starting, so a manifest from another build can't mislabel frames. The maps
themselves are never sent to Gregale.

`issues.stats()` reports `mappedFrames` and `unmappedFrames`, so you can check
that mapping works.

## Publish maps to the deployment

Publish the manifest to one deployment, and Gregale maps frames for every event
that deployment's reporting token sends:

```sh
gregale debug issue source-map publish --app exports --deployment DEPLOYMENT_ID \
  --directory /app/dist --manifest-file dist/.gregale-issue-maps.json
gregale debug issue source-map get --app exports --deployment DEPLOYMENT_ID
```

Both print the readiness, for example
`Source maps ready: 1 maps for deployment …`. Then opt in on the reporter or
the event:

- Node: `symbolicationStrategy: 'deployment-source-maps-v1'` together with
  `groupingStrategy: 'failure-site-v1'` or `'cause-chain-v1'`. Use this or a
  local manifest, not both.
- REST: `"symbolication_strategy": "deployment-source-maps-v1"` with a Node
  stack trace or structured frames that include columns.
- OpenTelemetry: the string attribute
  `gregale.issue.symbolication_strategy=deployment-source-maps-v1`.

Each occurrence then carries a `symbolication` record with the manifest digest
and its mapped and unmapped frame counts. In the dashboard, **Reported frame
locations** shows the mapped frames.

Publish before you turn on reporting. If a deployment's maps are missing or
retired, opted-in events are deferred with `503 issue_source_maps_unavailable`
and `Retry-After: 60`.

An app keeps up to 32 published deployment sets. Free space by retiring old
ones:

```sh
gregale debug issue source-map retire --app exports --deployment OLD_DEPLOYMENT_ID
```

## Publish maps from the Gregale build

When Gregale builds your Node app from source, commit
`gregale.issue-source-maps.json` beside the workload's `package.json`:

```json
{"version": 1, "directory": "/app/dist"}
```

Configure your bundler to write flat `.map` files into that directory. Each
deploy then publishes the maps for its own deployment before the release takes
traffic, and a build with no maps, or with a missing referenced map, fails.
This works for Gregale's default Node builds; Dockerfile builds and other
languages reject the file. You still opt in to `deployment-source-maps-v1` on
the reporter.

## Publish maps while deploying

For bundles you build yourself, `gregale deploy` can publish the manifest to the
deployment it creates:

```sh
npx gregale-issue-source-maps dist dist/.gregale-issue-maps.json --replace
tar -czf release.tar.gz package.json dist src
gregale deploy --name exports --tarball release.tar.gz --no-traffic \
  --issue-source-maps dist/.gregale-issue-maps.json \
  --issue-source-map-directory /app/dist
```

`--issue-source-maps` is relative to the source root, and
`--issue-source-map-directory` is the matching absolute directory in the
running app. The CLI checks every bundle's digest before it creates anything,
and publishing needs `--no-traffic` (or `--traffic-percent=0`). Promote the
deployment once its maps are ready.

## Limits

- A reporter loads at most 32 maps, 512 KiB each and 4 MiB in total.
- A manifest scan reads at most 4,096 directory entries, 16 MiB per bundle and
  64 MiB of bundles.
- An app keeps up to 32 published deployment sets.
- Embedded `sourcesContent` is removed before anything is stored. Your
  original source files are never uploaded.

Turning on source maps can open new issues for failures that were grouped by
their minified frames before; old issues keep their history.

## Related

- [Report exceptions](issues-report-exceptions.md): set up the reporter.
- [Control how errors group](issues-grouping.md).
- [Issues reference](issues-reference.md#deployment-local-node-source-maps):
  every source-map option.
