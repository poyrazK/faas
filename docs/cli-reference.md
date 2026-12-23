# gregale CLI reference

Generated from the CLI's command manifest by `gregale man --markdown`. Do not edit by hand.

Local help: `gregale deploy --help` and `gregale app --help` show common tasks. Add `--all` to see every option grouped by purpose, or use `gregale help deploy --all`. This reference always lists every option.

App target: a command that takes `--app` and no other arguments also accepts the app as its first argument (`gregale alert list my-api` is `gregale alert list --app my-api`), and `app` verbs take the app after the verb (`gregale app scale my-api`), from `--app`, or from the linked checkout.

Earlier names: commands keep working under the names they had before the command tree (`gregale crons list` is `gregale cron list`); `gregale help --all --operator` lists them, and [The CLI command tree](cli-command-tree.md) maps each one.

Automation: put `--non-interactive` before the command to disable prompts and browser launches; use `--json` for structured output. Required confirmations must be supplied explicitly. With an agent key, put `--wait-for-approval` before the command to wait for a person to decide a request that needs approval, then retry it once, and `--agent-reason TEXT` (or `GREGALE_AGENT_REASON`) to tell that person what the request is for. Company projects: `gregale --org <slug> <command>` sends project commands to that organization's projects; command-local `--org` options keep their meaning. Connection selection: `gregale --profile <name> <command>`. Put this option before the command; command-local `--profile` options retain their documented meaning. Put `--debug-http` before the command for metadata-only HTTP diagnostics on stderr. Put `--http-timeout 90s` before the command to select a positive API request timeout; streams use it only while waiting for response headers. See [CLI configuration](cli-config.md) for connection profiles, environment precedence, HTTP timeouts and diagnostics.

API errors: when the server supplies a valid correlation header, text errors show `Request ID: <id>` and JSON errors include optional `request_id`. Include it when reporting a failure; [CLI configuration](cli-config.md#request-ids-on-api-errors) explains validation and retry behavior.

Read retries: put `--http-retries 3` before the command for up to three additional attempts on selected app, deployment and billing JSON reads. The default is zero; see [CLI configuration](cli-config.md#read-request-retries) for eligible requests, backoff and cancellation.

| Command | What it does |
|---|---|
| [`start`](#start) | Deploy a directory or review a private GitHub preview |
| [`resume`](#resume) | List unfinished deploy work, or recover a GitHub preview, production stage or public activation |
| [`promote`](#promote) | Stage and activate a verified GitHub repository preview |
| [`menu`](#menu) | Choose a common task and open its guided command |
| [`init`](#init) | Scaffold a project from a built-in template |
| [`deploy`](#deploy) | Deploy an app, function, or project |
| [`logs`](#logs) | Search an app&#39;s runtime logs and HTTP requests, or follow them |
| [`status`](#status) | Show what this checkout targets, or Gregale&#39;s platform status |
| [`open`](#open) | Open an app&#39;s URL in your browser |
| [`rollback`](#rollback) | Restore a previous deployment, or check an exact historical rollback |
| [`run`](#run) | Run code, or one command from an image, in a disposable sandbox |
| [`add`](#add) | Provision and bind managed resources to an app |
| [`link`](#link) | Link this checkout to a Gregale project |
| [`unlink`](#unlink) | Remove the linked project from this checkout |
| [`login`](#login) | Authenticate this machine |
| [`logout`](#logout) | Revoke the managed CLI session and remove the stored token |
| [`signup`](#signup) | Create a new account |
| [`whoami`](#whoami) | Show the authenticated account |
| [`completion`](#completion) | Generate shell completion scripts or install them interactively |
| [`version`](#version) | Print the CLI version |
| [`update`](#update) | Update the CLI to the newest release |
| [`man`](#man) | Print the CLI manual page, or one command&#39;s page |
| [`guide`](#guide) | Task pages, or search commands and docs for a task in your own words |
| [`release`](#release) | Inspect releases and control rollouts: canary, traffic, approvals |
| [`preview`](#preview) | Manage pull-request preview environments |
| [`project`](#project) | Inspect and recover repository projects |
| [`build`](#build) | Inspect builds, their provenance and SBOMs |
| [`github`](#github) | Connect GitHub and bind apps to repositories |
| [`registry`](#registry) | Manage registry credentials, signing keys and published images |
| [`test`](#test) | Run scenario suites, lifecycle checks, load tests and chaos |
| [`app`](#app) | Inspect, change, scale and operate apps |
| [`sandbox`](#sandbox) | Run code in disposable sandboxes and inspect past runs |
| [`invocation`](#invocation) | Run apps and functions, inspect calls and wait for results |
| [`function`](#function) | Generate typed clients for calls between a project&#39;s functions |
| [`env`](#env) | Set, list and sync an app&#39;s sealed variables |
| [`secret-group`](#secret-group) | Share sealed values across projects and apps |
| [`domain`](#domain) | Manage custom domains |
| [`edge`](#edge) | Manage edge rules, rule lists, caching and CORS |
| [`api`](#api) | Manage your API: routes, OpenAPI spec, consumers and tenants |
| [`flag`](#flag) | Roll out feature flags to selected customers |
| [`postgres`](#postgres) | Create, attach and restore managed PostgreSQL databases |
| [`redis`](#redis) | Create and bind Redis-compatible caches (Valkey) |
| [`bucket`](#bucket) | Manage object storage buckets |
| [`export`](#export) | Verify and compare saved JSON Lines exports offline |
| [`data-api`](#data-api) | Generate an API from a PostgreSQL schema |
| [`ai`](#ai) | Configure the AI gateway |
| [`realtime`](#realtime) | Manage realtime endpoints, channels and connections |
| [`cron`](#cron) | Schedule requests and commands |
| [`job`](#job) | Manage jobs that run to completion |
| [`workflow`](#workflow) | Manage durable workflows |
| [`webhook`](#webhook) | Register webhooks and deliver events to them |
| [`metric`](#metric) | Show app metrics, request breakdowns and the service map |
| [`debug`](#debug) | Inspect requests, traces, issues, profiles and regressions |
| [`insight`](#insight) | Count product events, funnels and retention, by flag variant |
| [`audit`](#audit) | Search your account&#39;s audit log |
| [`alert`](#alert) | Manage alert rules, channels, incidents, SLOs and checks |
| [`mcp`](#mcp) | Connect agents, host MCP servers, or call MCP tools |
| [`agent`](#agent) | Put an agent on your site, configure hosted MCP and manage missions |
| [`account`](#account) | Manage your account, MFA and data exports |
| [`org`](#org) | Manage orgs, members and invitations |
| [`key`](#key) | Manage your account&#39;s API keys |
| [`billing`](#billing) | Manage plan, payment, usage, invoices and spend cap |
| [`feature`](#feature) | See Gregale features and join early access |
| [`config`](#config) | Manage local CLI settings, profiles and presets |

## start

Deploy a directory or review a private GitHub preview

`gregale start [path] [--source-root <DIR>] [--start-command <CMD>] [--name <SLUG>] [--resume <RUN_ID>] [--yes] [--check-path <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--source-root <DIR>` | App directory within the GitHub repository |  |
| `--start-command <CMD>` | Start command to pin when the repository has none Gregale can trust |  |
| `--name <SLUG>` | review a new app from one unlinked HTTP source directory |  |
| `--resume <RUN_ID>` | continue the reviewed first deploy |  |
| `--yes` | apply the reviewed run or retry its unchanged submission |  |
| `--check-path <PATH>` | test an app-relative GET on the accepted deployment |  |

Examples:

```sh
gregale start
gregale start ./my-api
gregale start https://github.com/acme/api
gregale start https://github.com/acme/api/pull/42 --source-root api
gregale --non-interactive --json start ./my-api --name my-api
gregale --non-interactive --json start --resume RUN_ID --yes
```


## resume

List unfinished deploy work, or recover a GitHub preview, production stage or public activation

`gregale resume [GITHUB_URL]`

Without a URL, lists every deploy left in progress (first Git previews, releases still building, staged or rolling out, and first deploys reviewed on this machine) with the command that continues each. In a terminal, pick one to continue; promotions are printed, never run.

Examples:

```sh
gregale resume
gregale --json resume
gregale resume https://github.com/acme/api
gregale --json resume https://github.com/acme/api/pull/42
```


## promote

Stage and activate a verified GitHub repository preview

`gregale promote [URL]`

Examples:

```sh
gregale promote
gregale promote https://github.com/acme/api
gregale --json promote
```


## menu

Choose a common task and open its guided command

`gregale menu`

Examples:

```sh
gregale menu
```


## init

Scaffold a project from a built-in template

`gregale init [--template <NAME>] [--path <DIR>] [--deploy] [--name <SLUG>] [--agents] [--dry-run] [--secrets-file <PATH>] [--list] [--no-mcp]`

--agents sets up an existing project for coding agents: it adds a Gregale section to AGENTS.md, makes an existing CLAUDE.md import AGENTS.md, and points Gemini CLI at AGENTS.md in a project with a .gemini folder. Codex, Cursor and Antigravity read AGENTS.md on their own. A second run replaces the section in place.

| Flag | Meaning | |
|---|---|---|
| `--template <NAME>` | template name (required unless --agents) | one of `hello-node` · `hello-python` · `hello-go` · `hello-node-private` · `cron-example` · `function-node` · `function-python` · `function-go` · `function-node24` · `function-python313` · `function-rust` · `event-worker` · `queue-worker` · `s3-uploader` · `object-storage-node` · `object-storage-python` · `slack-bot` · `rest-api-postgres` · `rest-api-postgres-python` · `cron-worker` · `webhook-receiver` · `ai-chat` · `secret-reload-node` · `customer-platform` · `mcp-node` · `mcp-node-tasks` · `mcp-go` · `mcp-go-tasks` · `mcp-python` · `mcp-python-tasks` · `data-api` · `data-api-starter` · `data-api-teams` · `data-api-support-console` · `flags-node` · `web-watch` · `web-agent` |
| `--path <DIR>` | target directory (required unless --agents, which defaults to .) |  |
| `--deploy` | deploy after scaffolding |  |
| `--name <SLUG>` | app slug used with --deploy, or the app --agents deploys (default: the linked app, else the directory name) |  |
| `--agents` | set up an existing project for coding agents instead of scaffolding one |  |
| `--dry-run` | with --agents, show the changes without writing them |  |
| `--secrets-file <PATH>` | seal KEY=VALUE pairs before the first deployment (requires --deploy) |  |
| `--list` | list available templates |  |
| `--no-mcp` | do not write .mcp.json, which offers Gregale&#39;s MCP server to agents opened in the project |  |

Examples:

```sh
gregale init --list
gregale init --template hello-node --path ./my-api
gregale init --agents --name my-api
```


## deploy

Deploy an app, function, or project

`gregale deploy [<subcommand>] [--atomic] [--add-services] [--verify] [--workers] [--stabilize] [--progressive] [--worker-health] [--migrate] [--release-secrets-file <PATH>] [--release-secrets-request-id <ID>] [--config-file <PATH>] [--image <REF>] [--docker-config <PATH>] [--local-image <NAME>] [--boot] [--boot-env-file <FILE>] [--image-archive <PATH>] [--local-images] [--tarball <PATH>] [--path <DIR>] [--source <auto|head|worktree>] [--worktree] [--anonymous] [--repo <OWNER/NAME>] [--repository <OWNER/NAME>] [--install-id <N>] [--production-branch <BRANCH>] [--ref <REF>] [--source-branch <BRANCH>] [--github] [--pinned-sha <SHA>] [--pin-action] [--template <NAME>] [--dockerfile] [--issue-source-maps <PATH>] [--issue-source-map-directory <PATH>] [--runtime <RUNTIME>] [--handler <HANDLER>] [--name <SLUG>] [--size <SIZE>] [--profile <SIZE>] [--vcpu <N>] [--execution-mode <MODE>] [--restart-policy <POLICY>] [--startup-deadline-s <SECONDS>] [--max-retries <N>] [--function] [--app] [--only <SLUGS>] [--project] [--env <SLUG>] [--reason <text>] [--tag <TAG>] [--deployed-by <NAME>] [--pr-number <N>] [--exclude <SLUGS>] [--show-affected] [--persist-exclude] [--project-slug <SLUG>] [--prefix <PREFIX>] [--adopt] [--rollout <MODE>] [--override-freeze <REASON>] [--at <WHEN>] [--release-notify <CHANNEL,...>] [--canary-preset <PRESET>] [--canary-stages <STAGES>] [--safe] [--require-authn] [--no-require-authn] [--platform-tenant-required] [--no-platform-tenant-required] [--app-protocol <PROTOCOL>] [--traffic-percent <PERCENT>] [--no-traffic] [--rollback-on-5xx] [--queue-canary-binding <NAME>]... [--healthcheck-path <PATH>] [--readiness-path <PATH>] [--healthcheck-grpc] [--healthcheck-grpc-service <SERVICE>] [--disable-startup-cpu-boost] [--mcp-task-migration-override] [--no-triggers] [--wait] [--no-wait] [--create-only] [--timeout <DURATION>] [--idempotency-key <KEY>] [--resume-upload-id <ID>] [--first-deploy-target <ID|new>] [--secrets-file <PATH>] [--secret-scan <on|off>] [--diff] [--preview] [--plan] [--dry-run] [--event-fixtures <PATH>] [--event-history-from <RFC3339>] [--event-history-until <RFC3339>] [--event-history-limit <N>] [--max-event-loss <N>] [--postgres-capacity] [--postgres-pool-max <N>] [--explain-files] [--yes] [--strict] [--lenient] [--server-diff] [--doctor-strict] [--no-doctor]`

Source defaults to committed HEAD when origin exists; otherwise local files. Use --source=worktree to include local changes.

RAM/CPU: use --size SIZE (--profile SIZE after the command is deprecated). Connection: use --profile NAME before the command.

Projects: --project, --only SLUGS; Compose keys/RAM: gregale guide compose-keys

Traffic: --rollout MODE. Retry failed: gregale release attempt retry SESSION_ID

| Flag | Meaning | |
|---|---|---|
| `--atomic` | publish an existing HTTP project only after all zero-traffic candidates are ready; requires --project |  |
| `--add-services` | reserve new HTTP services and publish them with the atomic project release |  |
| `--verify` | verify critical probe routes after atomic cutover and automatically restore the previous project on regression; requires --atomic |  |
| `--workers` | include one push-queue worker in a verified atomic project release |  |
| `--stabilize` | monitor health for ten minutes after progressive rollout succeeds |  |
| `--progressive` | route project traffic at 5%, 25%, then 100%; requires paired configuration and verification |  |
| `--worker-health` | require real worker job health; requires --workers |  |
| `--migrate` | run one backward-compatible migration before verified atomic cutover |  |
| `--release-secrets-file <PATH>` | rotate complete production secret snapshots with atomic verified HTTP source |  |
| `--release-secrets-request-id <ID>` | replay the printed encrypted staging request |  |
| `--config-file <PATH>` | activate non-secret workload variables with an atomic verified release |  |
| `--image <REF>` | deploy a digest-pinned container image |  |
| `--docker-config <PATH>` | with --image, save the credential `docker login` stored for the image&#39;s registry (config.json or its directory, credential helpers included) to the app before deploying; in a Compose project, save the credentials for its image: services&#39; registries to the project |  |
| `--local-image <NAME>` | deploy a linux/amd64 image from this machine&#39;s Docker without a registry (uploads `docker save` output) |  |
| `--boot` | with --local-image, first run the image with local Docker (as `doctor --boot` does) and stop before saving or uploading it if it crashes, listens on the wrong address, runs out of memory or fails --healthcheck-path, --healthcheck-grpc or its HEALTHCHECK; with --local-images, boot the whole Compose project that way first |  |
| `--boot-env-file <FILE>` | with --boot, KEY=VALUE lines for the local boot only (docker env-file format); nothing in it is uploaded |  |
| `--image-archive <PATH>` | deploy a linux/amd64 image from a `docker save` archive without a registry |  |
| `--local-images` | deploy a Compose project from local Docker: build its build: services with `docker compose build` and upload them, with image: tags that exist only on this machine, instead of building in Gregale or pulling from a registry |  |
| `--tarball <PATH>` | deploy from a source tarball |  |
| `--path <DIR>` | source directory (default: current directory) |  |
| `--source <auto|head|worktree>` | local source policy (default: auto) | one of `auto` · `head` · `worktree` |
| `--worktree` | deploy the selected source directory from the working tree, including local changes |  |
| `--anonymous` | deploy without an account when not logged in; prints a link a person opens to claim the app |  |
| `--repo <OWNER/NAME>` | deploy a GitHub repository (requires --ref) |  |
| `--repository <OWNER/NAME>` | bind a project to GitHub (requires --install-id) |  |
| `--install-id <N>` | GitHub installation ID (requires --repository) |  |
| `--production-branch <BRANCH>` | production branch for a project binding (default: main) |  |
| `--ref <REF>` | branch, tag, or 40-character SHA (required with --repo) |  |
| `--source-branch <BRANCH>` | reject promotion if the branch for a pinned --ref moves |  |
| `--github` | emit a GitHub Actions workflow snippet for the Gregale deploy action |  |
| `--pinned-sha <SHA>` | with --github only, pin the generated Action to this full 40-character commit SHA |  |
| `--pin-action` | with --github only, resolve the current v0 Action tag to its commit SHA |  |
| `--template <NAME>` | scaffold from a built-in template | one of `hello-node` · `hello-python` · `hello-go` · `hello-node-private` · `cron-example` · `function-node` · `function-python` · `function-go` · `function-node24` · `function-python313` · `function-rust` · `event-worker` · `queue-worker` · `s3-uploader` · `object-storage-node` · `object-storage-python` · `slack-bot` · `rest-api-postgres` · `rest-api-postgres-python` · `cron-worker` · `webhook-receiver` · `ai-chat` · `secret-reload-node` · `customer-platform` · `mcp-node` · `mcp-node-tasks` · `mcp-go` · `mcp-go-tasks` · `mcp-python` · `mcp-python-tasks` · `data-api` · `data-api-starter` · `data-api-teams` · `data-api-support-console` · `flags-node` · `web-watch` · `web-agent` |
| `--dockerfile` | build with the supplied Dockerfile inside --tarball |  |
| `--issue-source-maps <PATH>` | publish a portable manifest from the selected source; requires zero production traffic |  |
| `--issue-source-map-directory <PATH>` | deployed bundle directory corresponding to the manifest directory |  |
| `--runtime <RUNTIME>` | function runtime | one of `node22` · `python312` · `go124` · `go124-alpine` · `node24` · `python313` · `binary` |
| `--handler <HANDLER>` | function handler |  |
| `--name <SLUG>` | app slug (default: source directory name) |  |
| `--size <SIZE>` | RAM/CPU size for one app; excludes --repo and project deploys | one of `micro` · `small` · `medium` · `large` · `xlarge` |
| `--profile <SIZE>` | deprecated: use --size |  |
| `--vcpu <N>` | assert the guest vCPU count, one per GB of RAM (omit to use the size&#39;s) |  |
| `--execution-mode <MODE>` | app lifecycle mode | one of `request` · `service` · `worker` · `job` |
| `--restart-policy <POLICY>` | app restart policy | one of `no` · `on-failure` · `always` · `unless-stopped` |
| `--startup-deadline-s <SECONDS>` | maximum startup seconds (0 uses plan default) |  |
| `--max-retries <N>` | maximum restart attempts (0 uses plan default) |  |
| `--function` | deploy as a function; skip shape auto-detection |  |
| `--app` | deploy as an app; skip shape auto-detection |  |
| `--only <SLUGS>` | workloads to apply; retain unselected project workloads (comma-separated) |  |
| `--project` | deploy all detected workloads as one project (slug defaults from --name or source) |  |
| `--env <SLUG>` | deploy to a registered project environment (defaults to linked context) (also --environment) |  |
| `--reason <text>` | free-text deploy reason (≤280 chars) |  |
| `--tag <TAG>` | deployment annotation tag | one of `incident_recovery` · `hotfix` · `scheduled_maintenance` · `compliance_hold` · `partner_request` |
| `--deployed-by <NAME>` | operator label (auto-resolved from git config user.name) |  |
| `--pr-number <N>` | GitHub PR number (positive int; 0 = absent). CI paths stamp via the GitHub Action. |  |
| `--exclude <SLUGS>` | omit workloads (comma-separated slugs; cannot combine with --only) |  |
| `--show-affected` | show workloads that deploy, stay unchanged, or are removed |  |
| `--persist-exclude` | save --exclude slugs for future project deploys |  |
| `--project-slug <SLUG>` | kebab slug for the project (one-key provision) |  |
| `--prefix <PREFIX>` | name new project apps &lt;prefix&gt;&lt;service&gt; (overrides x-gregale-slug-prefix) |  |
| `--adopt` | move your standalone apps named like new services into the project (they keep URLs, domains, secrets and history) |  |
| `--rollout <MODE>` | how this release reaches traffic: safe (adaptive canary with rollback; waits for 100%), fast (5% -&gt; 50% -&gt; 100%) or immediate; default: the app release policy | one of `safe` · `fast` · `immediate` |
| `--override-freeze <REASON>` | release to production during a deploy freeze; the reason is audited |  |
| `--at <WHEN>` | build now and start the production rollout at this time: +2h, 02:00, &#34;2026-10-22 02:00&#34; (local) or RFC 3339; freezes are checked then |  |
| `--release-notify <CHANNEL,...>` | Slack or email channels told when a scheduled release starts or cannot start (with --at) |  |
| `--canary-preset <PRESET>` | deprecated: use --rollout. Canary ladder preset | one of `none` · `slow` · `balanced` · `aggressive` · `1-10-50-100` · `adaptive` · `custom` |
| `--canary-stages <STAGES>` | deprecated: use --rollout; custom percent@duration canary stages (requires --canary-preset custom) |  |
| `--safe` | deprecated: use --rollout safe |  |
| `--require-authn` | require bearer auth on every request |  |
| `--no-require-authn` | drop the token requirement |  |
| `--platform-tenant-required` | require verified customer identity on selected apps (Hobby and above) |  |
| `--no-platform-tenant-required` | allow selected apps to receive traffic without customer identity |  |
| `--app-protocol <PROTOCOL>` | wire protocol selector | one of `http1` · `http2` · `grpc` |
| `--traffic-percent <PERCENT>` | deployment traffic split weight (0-100) |  |
| `--no-traffic` | stage with 0% production traffic and print the preview URL |  |
| `--rollback-on-5xx` | roll back after repeated first-wake 5xx responses |  |
| `--queue-canary-binding <NAME>` | declare safe queue canary support for this deployment |  |
| `--healthcheck-path <PATH>` | startup HTTP readiness path |  |
| `--readiness-path <PATH>` | steady-state readiness HTTP path; failing instances leave routing |  |
| `--healthcheck-grpc` | use standard gRPC health for startup readiness |  |
| `--healthcheck-grpc-service <SERVICE>` | service name (requires --healthcheck-grpc; default: overall server) |  |
| `--disable-startup-cpu-boost` | disable temporary CPU boost during VM startup |  |
| `--mcp-task-migration-override` | allow this deployment to replace incompatible MCP task workers once |  |
| `--no-triggers` | skip gregale.yaml trigger and async-route changes |  |
| `--wait` | wait for readiness; projects also wait for rollout and configuration (default) |  |
| `--no-wait` | return after deployment is queued |  |
| `--create-only` | create or reserve the app without uploading a deployment |  |
| `--timeout <DURATION>` | readiness wait limit; seconds or duration, e.g. 10m (default: 1200s; maximum: 24h) |  |
| `--idempotency-key <KEY>` | stable logical retry key for this deployment |  |
| `--resume-upload-id <ID>` | require this existing resumable upload on retry |  |
| `--first-deploy-target <ID|new>` | bind a hosted first deploy to a new or previously reviewed app identity |  |
| `--secrets-file <PATH>` | seal KEY=VALUE pairs before the first deployment |  |
| `--secret-scan <on|off>` | scan .env files before packing (default: on) | one of `on` · `off` |
| `--diff` | alias of --dry-run |  |
| `--preview` | print the local deploy plan (framework, port, resources); deploys nothing, no login, not a preview environment |  |
| `--plan` | alias of --preview |  |
| `--dry-run` | check against remote state without deploying |  |
| `--event-fixtures <PATH>` | compare active and proposed event routing for a single-app source dry run |  |
| `--event-history-from <RFC3339>` | inclusive acceptance timestamp for retained-event routing impact |  |
| `--event-history-until <RFC3339>` | exclusive acceptance timestamp for retained-event routing impact |  |
| `--event-history-limit <N>` | bound the retained-event scan (default 50, maximum 100) |  |
| `--max-event-loss <N>` | require a nonempty, untruncated history scan with at most N lost events, including with --lenient |  |
| `--postgres-capacity` | check PostgreSQL rollout overlap in an authenticated single-app dry run |  |
| `--postgres-pool-max <N>` | pool size per replica per database (1–1000); enables --postgres-capacity |  |
| `--explain-files` | with --dry-run, inspect local payload files and exclusion rules without login or remote calls |  |
| `--yes` | skip the apply confirmation prompt |  |
| `--strict` | fail on schema/quota/env breaks (default with --dry-run, --diff, or --server-diff) |  |
| `--lenient` | allow diff breaks; requires --dry-run, --diff, or --server-diff; excludes --strict |  |
| `--server-diff` | preview changes using the server diff engine |  |
| `--doctor-strict` | run doctor before deploy and abort on errors |  |
| `--no-doctor` | skip the automatic local doctor preflight |  |

Examples:

```sh
gregale deploy --preview
gregale deploy --source=head --name my-api
gregale deploy --path packages/api --source=worktree
```

### deploy check

Check local source, an image or project prerequisites before deploying

`gregale deploy check [--project] [--image <REF>] [--registry-user <USER>] [--registry-password-stdin] [--docker-config <PATH>] [--boot] [--env-file <FILE>] [--ram <MB>] [--healthcheck-path <PATH>] [--healthcheck-grpc] [--healthcheck-grpc-service <NAME>] [--execution-mode <MODE>] [--strict] [--app <SLUG>] [--project-slug <SLUG>] [--path <DIR>] [--source <MODE>] [--worktree] [--env <ENV>] [--from <ENV>] [--expected-state <SHA256>] [--atomic] [--add-services] [--verify] [--workers] [--worker-health] [--migrate] [--progressive] [--stabilize] [--sync-config] [--config-file <PATH>] [--secrets-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--project` | check the complete project&#39;s release prerequisites |  |
| `--image <REF>` | without --project: inspect this Linux/amd64 image without downloading layers |  |
| `--registry-user <USER>` | without --project: registry username; requires --registry-password-stdin |  |
| `--registry-password-stdin` | without --project: read the registry password or token from stdin |  |
| `--docker-config <PATH>` | without --project: with --image, use the credentials `docker login` stored for the image&#39;s registry, from this config.json or its directory |  |
| `--boot` | without --project: with --image, also run the image with local Docker and check it starts, answers GET / on 0.0.0.0:$PORT (gRPC health with --healthcheck-grpc) and stays up |  |
| `--env-file <FILE>` | without --project: with --boot, pass KEY=VALUE lines from this file to the container |  |
| `--ram <MB>` | without --project: with --boot, the container&#39;s memory limit in MB (default: --app&#39;s RAM, else your plan&#39;s default for a new app) |  |
| `--healthcheck-path <PATH>` | without --project: with --boot, probe this readiness path instead of / and require 2xx |  |
| `--healthcheck-grpc` | without --project: with --boot, probe standard gRPC health on $PORT and require SERVING |  |
| `--healthcheck-grpc-service <NAME>` | without --project: with --healthcheck-grpc, the service name to check (default: the whole server) |  |
| `--execution-mode <MODE>` | without --project: with --boot, the app&#39;s lifecycle mode (request\|service\|worker\|job); a worker must keep running and a job exit 0, with no HTTP check |  |
| `--strict` | without --project: exit 1 on warnings |  |
| `--app <SLUG>` | without --project: app whose env and secret names count as declared (defaults to linked context) |  |
| `--project-slug <SLUG>` | with --project: project slug (defaults to linked context or selected directory) |  |
| `--path <DIR>` | selected source directory |  |
| `--source <MODE>` | with --project: local source policy (default auto) | one of `auto` · `head` · `worktree` |
| `--worktree` | with --project: check local working tree changes |  |
| `--env <ENV>` | with --project: destination environment (default production) (also --environment) |  |
| `--from <ENV>` | with --project: source environment for a promotion check |  |
| `--expected-state <SHA256>` | with --project: compare a previous check&#39;s state hash |  |
| `--atomic` | with --project: check atomic source release prerequisites |  |
| `--add-services` | with --project: check HTTP service addition prerequisites |  |
| `--verify` | with --project: check critical health verification prerequisites |  |
| `--workers` | with --project: check push worker release prerequisites |  |
| `--worker-health` | with --project: require worker delivery health during deployment |  |
| `--migrate` | with --project: check one backward-compatible migration |  |
| `--progressive` | with --project: check progressive rollout prerequisites |  |
| `--stabilize` | with --project: check post-success monitoring prerequisites |  |
| `--sync-config` | with --project: check synchronized promotion configuration |  |
| `--config-file <PATH>` | with --project: proposed non-secret paired configuration |  |
| `--secrets-file <PATH>` | with --project: proposed secret input; only key names leave this machine |  |

Examples:

```sh
gregale deploy check
gregale deploy check --image ghcr.io/acme/api:1.2 --strict
gregale deploy check --project --json
gregale deploy check --project --atomic --verify
gregale deploy check --project --project-slug shop --from staging --env production --sync-config --verify
```

Without --project, checks local source or an image, as `gregale doctor` does; with --project, checks the project&#39;s release prerequisites against current state.

Flags marked &#34;with --project&#34; are refused without --project.

Without --project, a variable the source reads but .env, .gregale/env.json and the app&#39;s env and secrets do not declare is an error; when the app&#39;s env cannot be read (no linked app or --app, or logged out), it is a warning.


## logs

Search an app&#39;s runtime logs and HTTP requests, or follow them

`gregale logs [<slug>] [--dry-run] [--view <NAME>] [--saved-view] [--clear-status] [--clear-grep] [--clear-level] [--clear-route] [--latest-failure] [--latest-request-error] [--interactive] [--follow] [--deployment <ID>] [--release <ID|vN>] [--source <SOURCE>] [--grep <SUBSTR>] [--since <15m|3d|RFC3339>] [--level <LEVEL>] [--status <100..599>] [--route <METHOD /path>] [--request <ID>] [--trace <TRACE_ID>] [--project <SLUG>] [--service <NAME,...>] [--limit <N>] [--all] [--explain] [--archive] [--instance <ID>] [--date <DAY>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview effective target, source, and filters offline; no authentication or remote reads |  |
| `--view <NAME>` | reuse a local log view with compatible one-off filter overrides; saved view stays unchanged |  |
| `--saved-view` | use the project-local preferred view and compatible overrides; excludes --view and other selectors |  |
| `--clear-status` | remove the saved status filter for one ordinary HTTP view query; excludes --status |  |
| `--clear-grep` | remove the saved text filter for one runtime view query; excludes --grep |  |
| `--clear-level` | remove the saved level filter for one runtime view query; excludes --level |  |
| `--clear-route` | remove the saved route filter for one HTTP view query; excludes --route |  |
| `--latest-failure` | select latest failed deployment and read up to 500 retained build/deploy entries; accepts only an app target |  |
| `--latest-request-error` | select newest retained HTTP 5xx row; default 15m window; accepts app, since, route |  |
| `--interactive` | choose source, time window, and filters and show the equivalent command |  |
| `--follow` | stream new runtime lines, or new HTTP requests with --source http, until interrupted |  |
| `--deployment <ID>` | deployment id or vN revision (default: latest) |  |
| `--release <ID|vN>` | release id or revision (alias for --deployment) |  |
| `--source <SOURCE>` | log source | one of `runtime` · `http` |
| `--grep <SUBSTR>` | only show lines containing this substring |  |
| `--since <15m|3d|RFC3339>` | lookback duration or RFC3339 timestamp |  |
| `--level <LEVEL>` | only show lines at this level | one of `info` · `warn` · `error` |
| `--status <100..599>` | only show HTTP requests with this status |  |
| `--route <METHOD /path>` | only show HTTP requests for this route label |  |
| `--request <ID>` | show one HTTP request by public request id or row id |  |
| `--trace <TRACE_ID>` | show HTTP access logs correlated with a W3C trace id |  |
| `--project <SLUG>` | read every service of a project together, each line prefixed with its service |  |
| `--service <NAME,...>` | with --project, only these services |  |
| `--limit <N>` | HTTP request page size (1..200) |  |
| `--all` | read every retained HTTP request page |  |
| `--explain` | summarize failures and error patterns; --json requires an unfiltered --deployment snapshot |  |
| `--archive` | read durable logs for one instance and UTC day |  |
| `--instance <ID>` | instance id for --archive (1..128 ASCII letters, numbers, dots, underscores, or hyphens) |  |
| `--date <DAY>` | UTC day for --archive: today, yesterday, or YYYY-MM-DD |  |

Examples:

```sh
gregale logs my-api --interactive
gregale logs my-api --follow
gregale logs my-api --follow --source http
gregale logs --project shop --follow
gregale logs my-api --since 1h --level error
gregale logs views save runtime-errors --since 1h --level error
gregale logs my-api --view runtime-errors
```

### logs export

Export retained project runtime logs for an exact time window

`gregale logs export --project <SLUG> --service <NAME,...> --since <RFC3339> --until <RFC3339>`

| Flag | Meaning | |
|---|---|---|
| `--project <SLUG>` | project slug | required |
| `--service <NAME,...>` | comma-separated service names | required |
| `--since <RFC3339>` | inclusive RFC3339 timestamp | required |
| `--until <RFC3339>` | exclusive RFC3339 timestamp | required |

Examples:

```sh
gregale logs export --project shop --service api,billing --since 2026-12-08T12:00:00Z --until 2026-12-08T12:15:00Z
```

### logs defaults

Show or manage the project-local preferred log view

Examples:

```sh
gregale logs defaults
gregale logs defaults --help
```

#### logs defaults set

Save one existing log view name locally

`gregale logs defaults set [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview the preference path and selected filters without saving |  |

Examples:

```sh
gregale logs defaults set errors --dry-run
```

#### logs defaults show

Show the preferred view, filters, reference health and preview

`gregale logs defaults show [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | target the preview command at an explicit, unverified app |  |

Examples:

```sh
gregale logs defaults show --app payments-api
```

#### logs defaults clear

Clear the local preference without changing saved views

`gregale logs defaults clear [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview the preference removal without deleting files |  |

Examples:

```sh
gregale logs defaults clear --dry-run
```

### logs view

Save, list and reuse log filters, locally or shared with the team

Examples:

```sh
gregale logs view save errors --since 1h --level error
gregale logs view save errors --shared --level error --app my-api
gregale logs view list --shared --app my-api
gregale logs view use errors --default
gregale logs my-api --view errors
```

Local views are what `logs views` manages; --shared stores a view on the server as `logs saved` does, so teammates and agents see it. Each verb takes the flags of the command it runs.

#### logs view list

List local or shared views

`gregale logs view list`

#### logs view show

Show one local view and its commands

`gregale logs view show <name>`

#### logs view save

Save filters as a local or shared view

`gregale logs view save <name>`

#### logs view delete

Delete a local or shared view

`gregale logs view delete <name>`

#### logs view rename

Rename a local view

`gregale logs view rename <old-name> <new-name>`

#### logs view copy

Copy a local view under a new name

`gregale logs view copy <source-name> <new-name>`

#### logs view update

Change a local view&#39;s filters

`gregale logs view update <name>`

#### logs view use

Make a local view the project&#39;s default

`gregale logs view use --default <name>`

| Flag | Meaning | |
|---|---|---|
| `--default` | save it as the project-local preferred view | required |

### logs views

List or manage reusable local log filters

`gregale logs views [copy|list|show|rename|update|delete|save] [--name <TEXT>] [--source <SOURCE>] [--details] [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--name <TEXT>` | list view names containing literal, case-sensitive text |  |
| `--source <SOURCE>` | list only saved views of this log source | one of `runtime` · `http` |
| `--details` | include saved filters and query/preview commands in JSON entries |  |
| `--app <SLUG>` | target generated commands at an explicit, unverified app |  |

Examples:

```sh
gregale logs views
gregale logs views --source http
gregale logs views --name errors
gregale --json logs views --details
gregale logs views list
gregale logs views --help
```

#### logs views copy

Copy saved filters as a starting point; the source is kept

`gregale logs views copy [--dry-run] <source-name> <new-name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview filters and destination without writing |  |

Examples:

```sh
gregale logs views copy errors checkout-errors
```

#### logs views list

List saved log views and copyable query previews

`gregale logs views list [--name <TEXT>] [--source <SOURCE>] [--details] [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--name <TEXT>` | list view names containing literal, case-sensitive text |  |
| `--source <SOURCE>` | list only saved views of this log source; HTTP includes latest-error views | one of `runtime` · `http` |
| `--details` | include saved filters and query/preview commands in JSON entries |  |
| `--app <SLUG>` | target generated commands at an explicit, unverified app |  |

Examples:

```sh
gregale logs views list
gregale --json logs views list --details
```

#### logs views show

Show saved filters and copyable query previews

`gregale logs views show [--app <SLUG>] [--details] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | target generated commands at an explicit, unverified app |  |
| `--details` | include saved filters and query/preview commands in JSON output |  |

Examples:

```sh
gregale logs views show errors --app my-api
gregale --json logs views show errors --app my-api --details
```

#### logs views rename

Rename a saved view without changing filters

`gregale logs views rename [--dry-run] <old-name> <new-name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview filters, destination, and preferred-view impact without writing |  |

Never overwrites another view.

#### logs views update

Change selected filters; omitted settings are kept

`gregale logs views update [--dry-run] [--since <DURATION>] [--route <PATH>] [--grep <TEXT>] [--level <LEVEL>] [--status <N>] [--limit <N>] [--follow] [--clear-route] [--clear-grep] [--clear-level] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | validate proposed filters and show their run command without saving |  |
| `--since <DURATION>` | replace relative window |  |
| `--route <PATH>` | replace HTTP route |  |
| `--grep <TEXT>` | replace runtime text filter |  |
| `--level <LEVEL>` | replace runtime level |  |
| `--status <N>` | replace HTTP status; 0 clears it |  |
| `--limit <N>` | replace normal HTTP page size |  |
| `--follow` | replace runtime follow mode; false disables it |  |
| `--clear-route` | remove route filter |  |
| `--clear-grep` | remove text filter |  |
| `--clear-level` | remove level filter |  |

The view type is preserved.

#### logs views delete

Delete a local log view

`gregale logs views delete [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview source, filters, and storage path without deleting |  |

Examples:

```sh
gregale logs views delete checkout-errors --dry-run
```

#### logs views save

Save filters as a named view

`gregale logs views save [--dry-run] [--latest-request-error] [--source <SOURCE>] [--since <DURATION>] [--level <LEVEL>] [--grep <TEXT>] [--follow] [--status <100..599>] [--route <PATH>] [--limit <1..200>] [--replace] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview proposed filters, replacement, and commands without saving |  |
| `--latest-request-error` | save newest HTTP 5xx selection with a relative window and optional route |  |
| `--source <SOURCE>` | runtime (default) or http | one of `runtime` · `http` |
| `--since <DURATION>` | relative window (default 15m) |  |
| `--level <LEVEL>` | runtime log level |  |
| `--grep <TEXT>` | runtime text filter |  |
| `--follow` | follow runtime output |  |
| `--status <100..599>` | exact HTTP status |  |
| `--route <PATH>` | HTTP route filter |  |
| `--limit <1..200>` | HTTP page size (default 100) |  |
| `--replace` | replace an existing view |  |

### logs drain

Ship app runtime logs to an HTTP JSON or OTLP endpoint

#### logs drain list

List an app&#39;s log drains

`gregale logs drain list [--app <SLUG>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |

Examples:

```sh
gregale logs drain list --app my-app
```

#### logs drain create

Add a log drain; the credential is read from an environment variable

`gregale logs drain create [--app <SLUG>] --url <URL> [--kind <KIND>] [--auth-header-env <ENV>] [--disabled] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--url <URL>` | destination URL | required |
| `--kind <KIND>` | destination format (default http_json) | one of `http_json` · `otlp` |
| `--auth-header-env <ENV>` | environment variable holding the Authorization value (&#39;Bearer …&#39;) or one &#39;Name: value&#39; header |  |
| `--disabled` | create the drain disabled |  |

Examples:

```sh
LOG_TOKEN='Bearer …' gregale logs drain create --app my-app --url https://logs.example.com/ingest --auth-header-env LOG_TOKEN
```

#### logs drain get

Show one log drain (credential masked)

`gregale logs drain get [--app <SLUG>] --id <ID> [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--id <ID>` | log drain id | required |

#### logs drain health

Show delivery health: queue, delivered, failed and last error

`gregale logs drain health [--app <SLUG>] --id <ID> [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--id <ID>` | log drain id | required |

Examples:

```sh
gregale logs drain health --app my-app --id <drain-id>
```

#### logs drain update

Change a drain&#39;s URL or credential, or pause and resume it

`gregale logs drain update [--app <SLUG>] --id <ID> [--url <URL>] [--auth-header-env <ENV>] [--enable] [--disable] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--id <ID>` | log drain id | required |
| `--url <URL>` | new destination URL |  |
| `--auth-header-env <ENV>` | environment variable holding the new Authorization value (&#39;Bearer …&#39;) or one &#39;Name: value&#39; header |  |
| `--enable` | resume delivery |  |
| `--disable` | pause delivery |  |

#### logs drain delete

Delete a log drain

`gregale logs drain delete [--app <SLUG>] --id <ID> [--yes] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--id <ID>` | log drain id | required |
| `--yes` | confirm deletion without prompting |  |


## status

Show what this checkout targets, or Gregale&#39;s platform status

`gregale status [--app <SLUG>] [--platform]`

In a linked checkout (or with --app), shows the project, app, environment, state and account. Elsewhere, and with --platform, shows Gregale&#39;s platform status.

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | show this app instead of the linked one |  |
| `--platform` | show Gregale&#39;s platform status |  |

Examples:

```sh
gregale status
gregale status --app my-api
gregale status --platform
```


## open

Open an app&#39;s URL in your browser

`gregale open [<subcommand>] [<slug>] [--app <SLUG>] [--dashboard]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (same as the &lt;slug&gt; positional; defaults to linked context) |  |
| `--dashboard` | open the dashboard page instead of the live URL |  |

### open docs

Open a CLI docs page

Usage: open docs [&lt;slug&gt;].

### open dashboard

Open the account dashboard in your browser

`gregale open dashboard [--stateless]`

| Flag | Meaning | |
|---|---|---|
| `--stateless` | open the stateless-advisory landing page instead of the account page |  |


## rollback

Restore a previous deployment, or check an exact historical rollback

`gregale rollback [<subcommand>] <slug> [--app <SLUG>] [--interactive] [--to <deployment_id|vN>] [--last-healthy] [--expected-current <deployment_id|vN>] [--from-promotion <ATTEMPT_ID>] [--to-last-passing <DEPLOYMENT_ID>] [--from-incident <INCIDENT_ID>] [--from-comparison <COMPARISON_ID>] [--reason <TEXT>] [--yes] [--acknowledge-releases] [--restore-databases] [--verify] [--cutover-within <duration>] [--verify-before-cutover] [--undo-on-health-failure] [--verify-live-traffic] [--progressive] [--guard-regressions] [--traffic-window <duration>] [--verify-latency] [--undo-on-live-traffic-failure] [--undo-on-latency-failure] [--health-timeout <duration>] [--stabilize-for <duration>] [--consecutive-successes <count>] [--restore-plan-hash <SHA256>] [--wait] [--wait-for-recovery] [--no-wait] [--timeout <duration>] [--poll-interval <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (same as the &lt;slug&gt; positional) |  |
| `--interactive` | choose and review a historical release, confirm, and follow rollback progress |  |
| `--to <deployment_id|vN>` | target deployment id or vN revision (e.g. v41) |  |
| `--last-healthy` | require the last verified production release and stop on any blocker |  |
| `--expected-current <deployment_id|vN>` | exact completed serving deployment with --to or --last-healthy |  |
| `--from-promotion <ATTEMPT_ID>` | restore the exact predecessor recorded by this promotion and verify production |  |
| `--to-last-passing <DEPLOYMENT_ID>` | restore the exact last passing deployment from production diagnosis, with --from-promotion |  |
| `--from-incident <INCIDENT_ID>` | restore the production regression baseline and verify the recorded GET route |  |
| `--from-comparison <COMPARISON_ID>` | restore the exact predecessor of a failed comparison repair and verify its original GET |  |
| `--reason <TEXT>` | one-line reason of at most 256 bytes for a checked rollback |  |
| `--yes` | confirm the reviewed rollback |  |
| `--acknowledge-releases` | confirm the listed release commands. A code-only rollback leaves their database changes in place |  |
| `--restore-databases` | restore a copy from before the earliest affected migration and pause the app to switch to it |  |
| `--verify` | verify the restored release over public HTTP after checked code rollback |  |
| `--cutover-within <duration>` | limit time to routing, including partial stages through 100% for progressive rollback |  |
| `--verify-before-cutover` | probe the prepared revision at zero traffic before routing (requires --verify) |  |
| `--undo-on-health-failure` | start one protected undo after a confirmed production 5xx (requires --verify) |  |
| `--verify-live-traffic` | verify production route 5xx budgets after rollback (requires --verify) |  |
| `--progressive` | shift a checked request-mode rollback through 10%, 50% and 100% with health, 5xx and p95 checks (adds 10m to the default wait) |  |
| `--guard-regressions` | require healthy 5xx and p95 comparisons with the predecessor at each partial split (requires --progressive) |  |
| `--traffic-window <duration>` | allow 3m fallback windows for sparse guarded rollback traffic |  |
| `--verify-latency` | include production p95 latency budgets in live traffic verification (requires --verify) |  |
| `--undo-on-live-traffic-failure` | start one protected undo after a confirmed 5xx budget breach (requires --verify-live-traffic) |  |
| `--undo-on-latency-failure` | start one protected undo after a confirmed p95 breach (requires --progressive and --guard-regressions) |  |
| `--health-timeout <duration>` | deadline for restored app health checks (default 2m) |  |
| `--stabilize-for <duration>` | required healthy interval after rollback (default 30s) |  |
| `--consecutive-successes <count>` | minimum consecutive successful health rounds (default 3) |  |
| `--restore-plan-hash <SHA256>` | require the reviewed --restore-impact plan with --restore-databases and --acknowledge-releases |  |
| `--wait` | wait for the rollback and any automatic undo decision |  |
| `--wait-for-recovery` | follow automatic undo through live traffic verification (default timeout 20m) |  |
| `--no-wait` | return once a plain rollback is requested instead of waiting for the previous release to serve |  |
| `--timeout <duration>` | wait deadline (default 10m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale rollback my-api --interactive
gregale rollback my-api
gregale rollback my-api --to v41
gregale rollback --app my-api --to v41
gregale rollback my-api --to v41 --expected-current v42 --wait
gregale rollback my-api --to v41 --restore-databases
gregale release rollback --app my-api --from-promotion ATTEMPT_ID
gregale release rollback --from-incident INCIDENT_ID
gregale release rollback --app my-api --from-comparison COMPARISON_ID
```

### rollback protect

Keep a production revision and its signed layers for up to 7 days

`gregale rollback protect [<slug>] [--app <SLUG>] --to <deployment_id|vN> [--ttl <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--to <deployment_id|vN>` | production release to protect | required |
| `--ttl <duration>` | whole seconds from 1s through 168h (default 168h) |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale rollback protect my-api --to v43 --ttl 168h
```

### rollback check

Check code and database rollback readiness without changing the app

`gregale rollback check [<slug>] [--app <SLUG>] [--to <deployment_id|vN>] [--last-healthy] [--expected-current <deployment_id|vN>] [--restore-databases] [--progressive] [--guard-regressions] [--traffic-window <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--to <deployment_id|vN>` | release to check |  |
| `--last-healthy` | check the last verified production release |  |
| `--expected-current <deployment_id|vN>` | require this release to serve all traffic in the target scope |  |
| `--restore-databases` | use database restore readiness for the exit code (default is code rollback) |  |
| `--progressive` | estimate eligible samples at the 10% and 50% target splits for a code rollback |  |
| `--guard-regressions` | include sample requirements for the predecessor (requires --progressive) |  |
| `--traffic-window <duration>` | estimate samples for 3m fallback windows on a guarded rollback |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale rollback check my-api --to v41
gregale rollback check my-api --to v41 --expected-current v43 --restore-databases --json
gregale rollback check my-api --to v41 --progressive --guard-regressions --traffic-window 3m --json
```

Both checks are read-only. Exit zero means the selected preflight passed. A database switch still requires separate confirmation.

The progressive traffic estimate is advisory and does not affect the exit code.

### rollback diagnose

Inspect a code rollback or database switch and its production checks

`gregale rollback diagnose <slug> [<switch-id>] [--operation <UUID>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | checked code rollback operation UUID |  |
| `--json` | print the receipt and verification history |  |

Examples:

```sh
gregale rollback diagnose my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41
```

For a code rollback, use --operation with the rollback UUID. For a database rollback, supply the switch ID instead.

### rollback verify

Recheck failed production health without repeating a rollback

`gregale rollback verify <slug> [<switch-id>] [--operation <UUID>] [--timeout <duration>] [--poll-interval <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | checked code rollback operation UUID |  |
| `--timeout <duration>` | wait deadline (default 12m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | print the receipt and verification history |  |

Examples:

```sh
gregale rollback verify my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41
```

For a code rollback, use --operation with the rollback UUID. For a database rollback, supply the switch ID instead.

### rollback cancel

Cancel a pending checked rollback, including a partial traffic split

`gregale rollback cancel <slug> --operation <UUID> [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | pending checked rollback UUID | required |
| `--json` | print the cancellation receipt |  |

Examples:

```sh
gregale rollback cancel my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41
```

### rollback undo

Reverse one checked app rollback within its undo window

`gregale rollback undo <slug> --operation <UUID> [--dry-run] [--cutover-within <duration>] [--verify] [--verify-before-cutover] [--wait] [--timeout <duration>] [--poll-interval <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | original checked rollback operation UUID | required |
| `--dry-run` | preview the exact reverse move without changing traffic |  |
| `--cutover-within <duration>` | expire the undo if routing has not started within this duration |  |
| `--verify` | verify production after the undo |  |
| `--verify-before-cutover` | probe the prepared revision at zero traffic (requires --verify) |  |
| `--wait` | wait for routing and any requested health checks |  |
| `--timeout <duration>` | request and wait deadline (default 10m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | print the preview or operation receipt |  |

Examples:

```sh
gregale rollback undo my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41 --dry-run
```

Requires the original rollout to still serve all production traffic. Databases stay unchanged. Each rollback allows one accepted undo.

### rollback status

Read an exact rollback operation

`gregale rollback status [--operation <UUID>] [--wait] [--wait-for-recovery] [--timeout <duration>] [--poll-interval <duration>] [--json] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | accepted rollback operation UUID |  |
| `--wait` | wait for completion with a committed audit receipt |  |
| `--wait-for-recovery` | follow automatic undo from the original operation (default timeout 20m) |  |
| `--timeout <duration>` | wait deadline (default 10m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | print the operation receipt |  |

Waiting never submits another rollback.

With a switch ID in place of --operation, it shows a rollback that restores the database (`gregale rollback status &lt;slug&gt; &lt;switch-id&gt;`).

### rollback switches

List rollbacks that restored or are restoring the database

`gregale rollback switches [--json] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--json` | machine-readable output |  |


## run

Run code, or one command from an image, in a disposable sandbox

`gregale run [--customer-ref <REF>] [--image <REF>] [--interactive] [--tty] [--entrypoint <CMD|FILE>] [--env <KEY[=VALUE]>] [--env-file <FILE>] [--user <USER>] [--workdir <DIR>] [--registry-username <USER>] [--registry-password-stdin] [--docker-config <PATH>] [--ram <MB>] [--timeout <D>] [--pull <P>] [--detach] [--workflow-id <ID>] [--step-label <LABEL>] [--idempotency-key <KEY>] [--execution-class <CLASS>] [--environment <UUID>] [--profile <P>] [--runtime <R>] [--source <CODE>] [--file <PATH>] [--input <J|@file|->] [--timeout-ms <N>] [--memory-mb <N>] [--cpu-millicores <N>] [--ephemeral-disk-mb <N>] [--max-output-bytes <N>] [--input-file <PATH=LOCAL_FILE>] [--artifact-storage <MODE>] [--max-artifact-bytes <BYTES>] [--input-schema <PATH>] [--result-schema <PATH>] [--output-file <PATH>] [--output-dir <DIR>] [--wait] [--follow] [--poll-interval <D>] [--wait-timeout <D>]`

| Flag | Meaning | |
|---|---|---|
| `--customer-ref <REF>` | customer attribution; bindings determine narrow caller identity |  |
| `--image <REF>` | run one command from this OCI image in a fresh microVM; arguments after the flags replace the image CMD; the image can also be the first positional argument |  |
| `--interactive` | with --image, attach stdin and relay the session until the command exits (-i) |  |
| `--tty` | with --image --interactive, give the command a terminal (-t; -it for both) |  |
| `--entrypoint <CMD|FILE>` | with --image, override the image ENTRYPOINT; with --dir, the bundle file to execute |  |
| `--env <KEY[=VALUE]>` | with --image, KEY=VALUE environment variable, or KEY to pass the local value (repeatable; -e) |  |
| `--env-file <FILE>` | with --image, read KEY=VALUE lines from a file, docker env-file format (repeatable) |  |
| `--user <USER>` | with --image, run as name\|uid[:group\|gid] instead of the image USER (-u) |  |
| `--workdir <DIR>` | with --image, absolute working directory instead of the image WORKDIR (-w) |  |
| `--registry-username <USER>` | with --image, username for a private registry; the password comes from --registry-password-stdin, $GREGALE_REGISTRY_PASSWORD or a prompt |  |
| `--registry-password-stdin` | with --registry-username, read the registry password or token from stdin |  |
| `--docker-config <PATH>` | with --image, use the credentials `docker login` stored for the image&#39;s registry, from this config.json or its directory, including credential helpers |  |
| `--ram <MB>` | with --image, memory in MB (default: Job default) |  |
| `--timeout <D>` | with --image, task deadline (default: the plan&#39;s Job ceiling) |  |
| `--pull <P>` | with --image, re-pull a cached tag (always) or reuse it (missing) | one of `missing` · `always` |
| `--detach` | with --image, queue the run and print its id without waiting (-d); otherwise output streams live |  |
| `--workflow-id <ID>` | caller-generated workflow grouping id |  |
| `--step-label <LABEL>` | short label for this step within --workflow-id |  |
| `--idempotency-key <KEY>` | with source Runs, stable key for retrying the same submission |  |
| `--execution-class <CLASS>` | standard or extended (up to five minutes) | one of `standard` · `extended` |
| `--environment <UUID>` | immutable ready dependency environment ID |  |
| `--profile <P>` | preinstalled dependencies (data requires python313) | one of `standard` · `python-data-v1` |
| `--runtime <R>` | runtime (node22\|node24\|python312\|python313) | one of `node22` · `node24` · `python312` · `python313` |
| `--source <CODE>` | inline source code |  |
| `--file <PATH>` | source file (regular file only) |  |
| `--input <J|@file|->` | JSON input (inline \| @file \| -) |  |
| `--timeout-ms <N>` | execution timeout |  |
| `--memory-mb <N>` | memory limit |  |
| `--cpu-millicores <N>` | CPU limit |  |
| `--ephemeral-disk-mb <N>` | ephemeral scratch size |  |
| `--max-output-bytes <N>` | combined output cap |  |
| `--input-file <PATH=LOCAL_FILE>` | data file below context.input_dir (repeatable) |  |
| `--artifact-storage <MODE>` | inline or stored output files |  |
| `--max-artifact-bytes <BYTES>` | stored output byte budget |  |
| `--input-schema <PATH>` | input JSON Schema file |  |
| `--result-schema <PATH>` | result JSON Schema file |  |
| `--output-file <PATH>` | output file below context.output_dir to export (repeatable) |  |
| `--output-dir <DIR>` | save artifacts locally; implies --wait |  |
| `--wait` | wait for terminal result |  |
| `--follow` | stream live output while waiting (also --watch) |  |
| `--poll-interval <D>` | status polling interval with --wait |  |
| `--wait-timeout <D>` | maximum client wait duration |  |

Examples:

```sh
gregale run --runtime python313 --source 'def main(input, context): return 42'
gregale run --runtime node22 --file ./script.js
gregale run --image alpine echo hello
gregale run --image python:3.12-slim -e MODE=batch python -c 'print(42)'
gregale run -it --image alpine sh
gregale run -u nobody -w /data --env-file .env alpine env
printf '%s' "$TOKEN" | gregale run --registry-username ci --registry-password-stdin ghcr.io/acme/tool:1.4 --version
gregale run --docker-config ~/.docker ghcr.io/acme/tool:1.4 --version
```


## add

Provision and bind managed resources to an app

`gregale add [<subcommand>]`

### add function

Scaffold a function that declares its own trigger and settings

`gregale add function [--trigger <KIND>] [--lang <LANG>] [--schedule <CRON>] [--queue <NAME>] [--bucket <NAME>] [--provider <PROVIDER>] [--path <DIR>] [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--trigger <KIND>` | what calls the function (default http) | one of `http` · `cron` · `queue` · `bucket` · `webhook` |
| `--lang <LANG>` | handler language (default: inferred from the project, else node) | one of `node` · `python` |
| `--schedule <CRON>` | cron schedule for --trigger cron |  |
| `--queue <NAME>` | queue for --trigger queue (default: the function name) |  |
| `--bucket <NAME>` | bucket for --trigger bucket |  |
| `--provider <PROVIDER>` | webhook provider for --trigger webhook | one of `stripe` · `generic` · `standard_webhooks` · `github` · `shopify` |
| `--path <DIR>` | project directory |  |
| `--dry-run` | show the files without writing them |  |

Examples:

```sh
gregale add function digest --trigger cron --schedule "0 8 * * *"
gregale add function thumbs --trigger bucket --bucket uploads --lang python
gregale add function payments --trigger webhook --provider stripe
```

Writes functions/&lt;name&gt;/ with a handler whose config `gregale deploy` reads without running it, and a test beside it. Nothing is created remotely.

### add postgres

Provision or attach PostgreSQL and inject DATABASE_URL

`gregale add postgres [--app <APP>] [--env <SCOPE>] [--scope <SCOPE>] [--database <REF>] [--region <REGION>] [--postgres-major <N>] [--class <CLASS>] [--availability <MODE>] [--scale-to-zero] [--environment-key <KEY>] [--access <MODE>] [--with-migrations] [--dry-run] [--wait-timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | environment scope (defaults to linked project environment) |  |
| `--scope <SCOPE>` | environment scope (alias for --env) |  |
| `--database <REF>` | existing database ID or name |  |
| `--region <REGION>` | region for a new database (default: the platform default) |  |
| `--postgres-major <N>` | PostgreSQL major version |  |
| `--class <CLASS>` | service class | one of `development` · `burstable` · `production` |
| `--availability <MODE>` | availability mode | one of `single_zone` · `high_availability` |
| `--scale-to-zero` | suspend compute when idle |  |
| `--environment-key <KEY>` | connection environment variable |  |
| `--access <MODE>` | credential access | one of `read_write` · `read_only` · `migration` · `data_api` · `session` |
| `--with-migrations` | also bind MIGRATION_DATABASE_URL for the app&#39;s release task |  |
| `--dry-run` | preview database and binding changes without applying them |  |
| `--wait-timeout <DURATION>` | readiness timeout |  |

Examples:

```sh
gregale add postgres --app checkout --scope staging --region eu-central-1 --with-migrations --dry-run --json
gregale add postgres --database orders --app checkout --scope staging --with-migrations
```

### add bucket

Provision or attach object storage and inject sealed S3 settings

`gregale add bucket [--app <APP>] [--env <SCOPE>] [--scope <SCOPE>] [--region <REGION>] [--object-lock] [--versioning] [--public] [--serve-at <PATH>] [--permission <MODE>] [--label <LABEL>] [--prefix <PREFIX>] [--key-prefix <KEYS/>] [--keyless] [--wait-timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | environment scope (defaults to linked project environment) |  |
| `--scope <SCOPE>` | environment scope (alias for --env) |  |
| `--region <REGION>` | object-storage region |  |
| `--object-lock` | create the bucket with Object Lock (permanent; keeps every version) |  |
| `--versioning` | create the bucket versioned (permanent; keeps every version) |  |
| `--public` | serve objects publicly from the app host |  |
| `--serve-at <PATH>` | public mount path |  |
| `--permission <MODE>` | compute binding permission | one of `read` · `write` · `read_write` |
| `--label <LABEL>` | bucket-scoped compute credential label |  |
| `--prefix <PREFIX>` | injected storage secret prefix |  |
| `--key-prefix <KEYS/>` | limit the binding to object keys under this prefix |  |
| `--keyless` | bind without a stored key; 30-minute workload credentials (preview) |  |
| `--wait-timeout <DURATION>` | readiness timeout |  |

### add redis

Declare a Redis-compatible cache in gregale.yaml and bind it

`gregale add redis [--app <APP>] [--environment-key <KEY>] [--memory <MB>] [--eviction-policy <POLICY>] [--idle-timeout <SECONDS>] [--no-save] [--dry-run] [name]`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | app slug (defaults to the linked app) |  |
| `--environment-key <KEY>` | variable that gets the cache&#39;s URL (default REDIS_URL) |  |
| `--memory <MB>` | data size in MB for a new cache, a multiple of 32 (default 128) |  |
| `--eviction-policy <POLICY>` | maxmemory policy for a new cache (default allkeys-lru) |  |
| `--idle-timeout <SECONDS>` | seconds without traffic before a new cache parks (default 900) |  |
| `--no-save` | create and bind only; leave gregale.yaml as it is |  |
| `--dry-run` | show what would change without changing anything |  |

Examples:

```sh
gregale add redis
gregale add redis sessions --memory 256 --environment-key CACHE_URL
gregale add redis sessions --app worker --no-save
```

Adds a caches: entry to gregale.yaml (created when missing). Every production deploy creates the cache when it is missing and binds it before the upload, so a new app starts with REDIS_URL; removing the entry unbinds it at the next deploy.

When the app already exists, the cache is created and bound now too. The name defaults to &lt;app&gt;-redis.

### add ai

Set up the AI gateway for an app in one step

`gregale add ai [--app <APP>] --provider <PROVIDER> [--integration <ID>] [--name <NAME>] [--origin <URL>] [--region <REGION>] [--key-env <NAME>] [--key-stdin] [--key-file <PATH>] [--no-env] [--env <SCOPE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | app slug (defaults to the linked app) |  |
| `--provider <PROVIDER>` | AI provider | required; one of `openai` · `anthropic` · `gemini` · `azure_openai` · `bedrock` · `vertex` |
| `--integration <ID>` | existing AI integration to bind instead of creating one |  |
| `--name <NAME>` | integration name (default the provider) |  |
| `--origin <URL>` | provider origin, for Azure OpenAI or an OpenAI-compatible API |  |
| `--region <REGION>` | provider region, for Bedrock and Vertex |  |
| `--key-env <NAME>` | environment variable holding the provider key (default the provider&#39;s usual one) |  |
| `--key-stdin` | read the provider key from stdin |  |
| `--key-file <PATH>` | file holding the provider key, such as a Vertex service-account key |  |
| `--no-env` | do not set the app&#39;s SDK settings |  |
| `--env <SCOPE>` | environment scope for the app&#39;s SDK settings (also --scope) |  |

Examples:

```sh
OPENAI_API_KEY=sk-... gregale add ai --app my-api --provider openai
gregale add ai --app my-api --provider vertex --region us-central1 --key-file key.json
gregale add ai --app my-api --provider azure_openai --origin https://my-resource.openai.azure.com --key-stdin
```

Creates an AI integration for the provider, or reuses one of the same name or --integration, stores the key from an environment variable, stdin or a file, and binds it to the app.

Sets GREGALE_AI_BASE_URL and, for OpenAI and Anthropic, the SDK&#39;s base URL and a placeholder key, so the app needs no code change. The app sees them on its next deploy or restart.


## link

Link this checkout to a Gregale project

`gregale link [<project-slug>] [--interactive] [--app <slug>] [--environment <environment>] [--env <environment>] [--no-gitignore]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose project, app, and environment, review defaults, and confirm saving |  |
| `--app <slug>` | workload/app slug for app-scoped commands; alone, links the app (and its project, if any) |  |
| `--environment <environment>` | default project environment scope |  |
| `--env <environment>` | alias for --environment |  |
| `--no-gitignore` | do not add .gregale/ to .gitignore |  |

Examples:

```sh
gregale link --interactive
gregale link my-project --interactive
gregale link my-project --app my-api --env staging
gregale link --app my-api
```


## unlink

Remove the linked project from this checkout

`gregale unlink`


## login

Authenticate this machine

`gregale login [--device] [--token <TOKEN>] [--token-stdin] [--insecure-storage]`

| Flag | Meaning | |
|---|---|---|
| `--device` | sign in with a code typed in a browser on another computer (SSH, headless) |  |
| `--token <TOKEN>` | use a pre-minted token (CI) |  |
| `--token-stdin` | read a pre-minted token from stdin (CI) |  |
| `--insecure-storage` | save the key to a plaintext file instead of the OS keychain (WSL, containers, SSH) |  |

Examples:

```sh
gregale login
gregale login --device
printf '%s' "$GREGALE_TOKEN" | gregale login --token-stdin
```


## logout

Revoke the managed CLI session and remove the stored token

`gregale logout`


## signup

Create a new account

`gregale signup [--email-only <EMAIL>] [--password-stdin]`

| Flag | Meaning | |
|---|---|---|
| `--email-only <EMAIL>` | send a one-time signup link to this email (no password prompt) |  |
| `--password-stdin` | read password from stdin (CI; mutually exclusive with --email-only) |  |


## whoami

Show the authenticated account

`gregale whoami`


## completion

Generate shell completion scripts or install them interactively

`gregale completion [<subcommand>]`

### completion install

Choose a shell, review files, and confirm completion setup

`gregale completion install --interactive`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | guide shell completion installation | required |

Examples:

```sh
gregale completion install --interactive
```

### completion bash

Print the bash completion script

### completion zsh

Print the zsh completion script

### completion fish

Print the fish completion script

### completion powershell

Print the powershell completion snippet


## version

Print the CLI version

`gregale version`


## update

Update the CLI to the newest release

`gregale update [--check] [--version <TAG>]`

Stable installs follow the newest stable release; prerelease installs follow the newest release.

The download is verified against the release&#39;s CLI-SHA256SUMS and must run before it replaces this binary.

An npm install prints the npm command instead of replacing files npm owns.

| Flag | Meaning | |
|---|---|---|
| `--check` | report whether a newer release exists without installing it |  |
| `--version <TAG>` | install this exact release tag, including an older one |  |

Examples:

```sh
gregale update
gregale update --check
gregale update --version v0.1.18
```


## man

Print the CLI manual page, or one command&#39;s page

`gregale man <command>`


## guide

Task pages, or search commands and docs for a task in your own words

`gregale guide [<task>|<question>] [--json]`

A question lists the matching commands, then docs sections from the docs shipped with this CLI and the live site. Preview pages show only when your account has that preview feature. GREGALE_DOCS_OFFLINE=1 skips the live site.

| Flag | Meaning | |
|---|---|---|
| `--json` | print the pages or the search results as JSON |  |

Examples:

```sh
gregale guide
gregale guide private-services
gregale guide "open an outbound tcp port"
```


## release

Inspect releases and control rollouts: canary, traffic, approvals

`gregale release [<subcommand>]`

### release list

List an app&#39;s deployments and manage named revision URLs

`gregale release list [--app <slug>] [--failed-only] [--limit <N>] [--before <CURSOR>] [--cursor <CURSOR>] [--all] [--wide]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (app-scoped deployment history) |  |
| `--failed-only` | show only failed deployments in fetched history |  |
| `--limit <N>` | page size (1-200) |  |
| `--before <CURSOR>` | alias for --cursor |  |
| `--cursor <CURSOR>` | opaque cursor from a prior page |  |
| `--all` | walk every page |  |
| `--wide` | include the revision (vN) and annotation columns (by / pr / tag / reason) |  |

Examples:

```sh
gregale release list my-api --limit 10
gregale release list --app my-api --wide
```

### release get

Print stages, terminal status, and failure guidance

`gregale release get [--app <SLUG>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; only needed to resolve a vN revision outside a linked project |  |

Examples:

```sh
gregale release get 00000000000000000000000000000001
gregale release get v42 --app my-api --json
```

### release stages

Print the closed 6-stage post-stream summary

`gregale release stages [--app <SLUG>] [--status] [--url] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; only needed to resolve a vN revision outside a linked project |  |
| `--status` | include terminal status and timing |  |
| `--url` | print only the deployment preview URL |  |

Examples:

```sh
gregale release stages 00000000000000000000000000000001
gregale release stages v42 --app my-api --status
```

### release summary

Show the release diff and rollback target

`gregale release summary [--interactive] [--app <SLUG>] [<id|vN>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a release from app history and show its summary |  |
| `--app <SLUG>` | app slug (defaults to linked context or interactive picker) |  |

Examples:

```sh
gregale release summary --app my-api --interactive
gregale release summary v42 --app my-api
gregale release summary v42 --app my-api --json
```

### release attempt

get · cancel · retry

#### release attempt get

Inspect an atomic project attempt and available recovery actions

`gregale release attempt get ATTEMPT_ID`

#### release attempt cancel

Stop a progressive rollout and request guarded baseline restoration

`gregale release attempt cancel [--request-id <ID>] [--generation <N>] ATTEMPT_ID`

| Flag | Meaning | |
|---|---|---|
| `--request-id <ID>` | reuse this control identity after an ambiguous response |  |
| `--generation <N>` | require this inspected checkpoint generation |  |

#### release attempt retry

Rebuild confirmed failed workloads from a saved project deploy

`gregale release attempt retry [--tarball <PATH>] [--path <DIR>] [--source <auto|head|worktree>] [--worktree] [--yes] [--no-wait] [--timeout <SECONDS>] SESSION_ID`

| Flag | Meaning | |
|---|---|---|
| `--tarball <PATH>` | source archive to rebuild |  |
| `--path <DIR>` | source directory to rebuild (default: current directory) |  |
| `--source <auto|head|worktree>` | local source policy (default: auto) | one of `auto` · `head` · `worktree` |
| `--worktree` | include working tree changes (alias for --source=worktree) |  |
| `--yes` | confirm the retry plan |  |
| `--no-wait` | return after acceptance |  |
| `--timeout <SECONDS>` | maximum wait seconds (default 1200) |  |

Examples:

```sh
gregale release attempt retry SESSION_ID --path . --source=worktree --yes
gregale release attempt retry SESSION_ID --tarball source.tar.gz --yes
```

### release logs

Print one deployment&#39;s build and deploy log

`gregale release logs [--app <SLUG>] [--limit <N>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; only needed to resolve a vN revision outside a linked project |  |
| `--limit <N>` | most recent log lines to print (1-5000) |  |

Examples:

```sh
gregale release logs v42 --app my-api
```

### release wait

Wait for readiness, rollout, or exact production verification

`gregale release wait [--app <SLUG>] [--for <CONDITION>] [--attempt <ID>] [--rollout] [--progress] [--timeout <SECONDS|DURATION>] <id|vN|latest>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for vN or latest outside a linked project |  |
| `--for <CONDITION>` | wait for Ready, Progressing, RolledOut, or ProductionVerified; exits 0 holds, 1 terminal, 3 timeout, 4 not found |  |
| `--attempt <ID>` | pin a promotion attempt when resuming ProductionVerified |  |
| `--rollout` | wait for safe rollout to reach 100% traffic |  |
| `--progress` | print rollout transitions while waiting (human output only) |  |
| `--timeout <SECONDS|DURATION>` | maximum wait (seconds, or a duration such as 10m) |  |

Examples:

```sh
gregale release wait <id|vN> --app my-api
gregale release wait 00000000000000000000000000000001
gregale release wait 00000000000000000000000000000001 --rollout --progress
gregale release wait 00000000000000000000000000000001 --for ProductionVerified
```

### release verify

Verify an application response from an exact live deployment

`gregale release verify [--app <SLUG>] [--path <PATH>] [--expect-json <JSON>] [--project-id <UUID>] [--environment-id <UUID>] <deployment-uuid>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--path <PATH>` | app-relative GET path (default /) |  |
| `--expect-json <JSON>` | require the response body to match this JSON value |  |
| `--project-id <UUID>` | project identity for a named environment (looked up when omitted) |  |
| `--environment-id <UUID>` | environment identity for a named environment (looked up when omitted) |  |

Examples:

```sh
gregale release verify DEPLOYMENT_UUID --app my-api --path /
gregale --non-interactive --json release verify DEPLOYMENT_UUID --app my-api
```

Available on every plan with deployment-write access. Sends an owner-authorized GET; public access is not verified.

### release cancel

Cancel one pending deployment

`gregale release cancel [--app <slug>] [--reason <REASON>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked project, or the deployment&#39;s own app) |  |
| `--reason <REASON>` | cancel reason (default user) | one of `user` · `auto_quota` · `auto_health` · `system` |

### release retry

Retry a failed deployment from a specific stage

`gregale release retry [--from <STAGE>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--from <STAGE>` | retry from this stage (defaults to the failing stage) | one of `source_download` · `dependency_restore` · `image_build` · `security_scan` · `snapshot_prepare` · `readiness` |

Choose the stage with --from.

A retry is a new deployment. Stage outputs are not kept between deployments, so a source build restarts from the original source; the build cache makes unchanged layers fast.

### release resume

Reconnect to a saved app or project deploy and finish pending checks

`gregale release resume [--app <SLUG>] [--timeout <SECONDS>] [SESSION_ID]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | select the most recent saved deploy for this app |  |
| `--timeout <SECONDS>` | maximum wait seconds (default 1200) |  |

Examples:

```sh
gregale release resume --app my-api
gregale release resume SESSION_ID --json
```

### release recover

Retry baseline health verification for a blocked progressive deploy

`gregale release recover [--request-id <ID>] [--generation <N>] ATTEMPT_ID`

| Flag | Meaning | |
|---|---|---|
| `--request-id <ID>` | reuse this control identity after an ambiguous response |  |
| `--generation <N>` | require this inspected checkpoint generation |  |

### release diff

Show what changed since the previous release

`gregale release diff [--against <ID|vN>] [--activation <ID|list>] [--cursor <CURSOR>] [--limit <N>] [--app <SLUG>] [--rollback-impact] [--restore-impact] [--performance-impact] [--trace-breakdown <ROUTE>] [--around-cutover] [--rollout-stage <STEP|UUID|latest|list>] [--since <DURATION>] [--until <RFC3339>] [--baseline-until <RFC3339>] [--target-until <RFC3339>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--against <ID|vN>` | release to compare with (default: the release that served before it) |  |
| `--activation <ID|list>` | select a committed project activation by ID or list recorded activations |  |
| `--cursor <CURSOR>` | next-page cursor for --activation list (also --after) |  |
| `--limit <N>` | page size for --activation list |  |
| `--app <SLUG>` | app slug, to resolve vN revisions |  |
| `--rollback-impact` | preview rollback from the serving release to the comparison baseline |  |
| `--restore-impact` | preview the managed database restore for the rollback pair |  |
| `--performance-impact` | compare per-route p95 latency, request counts, and 5xx rates for the release pair |  |
| `--trace-breakdown <ROUTE>` | compare slow-request trace patterns for one exact route label |  |
| `--around-cutover` | compare performance before and after the recorded handoff |  |
| `--rollout-stage <STEP|UUID|latest|list>` | list or compare recorded canary stages for the release pair |  |
| `--since <DURATION>` | window duration (default 1h, or 30m around cutover) |  |
| `--until <RFC3339>` | performance window end (defaults to now) |  |
| `--baseline-until <RFC3339>` | manual baseline window end with --around-cutover |  |
| `--target-until <RFC3339>` | manual target window end with --around-cutover |  |

Examples:

```sh
gregale release diff v42 --app my-api
gregale release diff v42 --against v38 --app my-api --rollback-impact --json
gregale release diff v42 --against v41 --app my-api --around-cutover --json
```

Covers code, config keys, packages, runtime settings and the release command.

With --rollback-impact, the positional release is expected to serve all traffic and the comparison baseline is the rollback target. The check is read-only.

### release timeline

Show a release&#39;s rollout, gates, approvals and history

`gregale release timeline [--app <SLUG>] [--routing-incident <ID>] [--preview-recovery] [--recovery-status] [--retryable-only] [--cursor <CURSOR>] [--approve-recovery <SELECTION>] [--recheck-receipt <EVENT_ID>] [--watch-receipt <EVENT_ID>] [--source <SOURCE>] [--expected-accepted-at <TIME>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug, to resolve vN revisions |  |
| `--routing-incident <ID>` | inspect delivery impact from this routing incident |  |
| `--preview-recovery` | review confirmed misses from the restored routing incident |  |
| `--recovery-status` | show approved items for the routing incident |  |
| `--retryable-only` | show only routing failures with a retry path |  |
| `--cursor <CURSOR>` | continue the routing recovery preview or status with its next cursor (also --after) |  |
| `--approve-recovery <SELECTION>` | approve the exact receipts in a routing recovery selection |  |
| `--recheck-receipt <EVENT_ID>` | recheck one receipt from the routing incident |  |
| `--watch-receipt <EVENT_ID>` | watch one unresolved receipt from the routing incident |  |
| `--source <SOURCE>` | source of the receipt to recheck or watch |  |
| `--expected-accepted-at <TIME>` | receipt acceptance timestamp, required when starting a watch |  |

Examples:

```sh
gregale release timeline v42 --app my-api
gregale release timeline v42 --app my-api --json
```

### release diagnose

Read the exact failing request recorded by a production promotion

`gregale release diagnose [--app <SLUG>] --from-promotion <ATTEMPT_ID> [--recheck <DEPLOYMENT_ID>] [--replay-id <UUID>] [--compare-with <DEPLOYMENT_ID>] [--comparison-id <UUID>] [--fixture-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--from-promotion <ATTEMPT_ID>` | original production promotion attempt | required |
| `--recheck <DEPLOYMENT_ID>` | replay the recorded GET on the exact release with a missing check |  |
| `--replay-id <UUID>` | read or retry an isolated replay by UUID |  |
| `--compare-with <DEPLOYMENT_ID>` | compare the recheck with this exact last passing release |  |
| `--comparison-id <UUID>` | read or retry an isolated comparison by UUID |  |
| `--fixture-file <PATH>` | synthetic JSON fixture file for the isolated runtime |  |

Examples:

```sh
gregale release diagnose --app my-api --from-promotion ATTEMPT_ID
```

### release repair

Reproduce a production failure locally or validate a repair patch

`gregale release repair [--app <SLUG>] [--from-promotion <ATTEMPT_ID>] [--from-incident <INCIDENT_ID>] [--from-comparison <COMPARISON_ID>] [--path <PATH>] [--source <PATH>] [--fetch] [--env-file <PATH>] [--check-fix] [--patch <FILE>] [--patch-run <ID>] [--revalidate] [--propose] [--fixture <FILE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--from-promotion <ATTEMPT_ID>` | original production promotion attempt |  |
| `--from-incident <INCIDENT_ID>` | original production regression incident |  |
| `--from-comparison <COMPARISON_ID>` | completed isolated replay comparison |  |
| `--path <PATH>` | separate local repair checkout |  |
| `--source <PATH>` | local source repository (defaults to the current checkout) |  |
| `--fetch` | fetch the pinned commit from GitHub if it is unavailable locally |  |
| `--env-file <PATH>` | file of local test values |  |
| `--check-fix` | run the same HTTP check after editing and record the tested Git tree |  |
| `--patch <FILE>` | queue hosted validation of a Git unified diff |  |
| `--patch-run <ID>` | read a saved hosted validation result |  |
| `--revalidate` | revalidate a saved GitHub repair on the current production base |  |
| `--propose` | propose and verify a repair from the passing release |  |
| `--fixture <FILE>` | synthetic JSON fixture for hosted validation |  |

Examples:

```sh
gregale release repair --from-incident INCIDENT_ID --path ../my-api-repair
gregale release repair --app my-api --from-comparison COMPARISON_ID --path ../my-api-repair
gregale release repair --app my-api --from-promotion ATTEMPT_ID --path ../my-api-repair
gregale release repair --app my-api --from-promotion ATTEMPT_ID --path ../my-api-repair --check-fix
```

Choose one source with --from-incident, --from-promotion or --from-comparison. An incident identifies its app.

### release fix

submit · verify

#### release fix submit

Review and open a draft PR from a locally verified production repair

`gregale release fix submit [--app <SLUG>] [--from-promotion <ATTEMPT_ID>] [--from-incident <INCIDENT_ID>] [--from-comparison <COMPARISON_ID>] [--path <PATH>] [--status] [--hosted] [--recover <REVIEW_ID>] [--remote-branch <BRANCH>] [--patch-run <ID>] [--verify-preview <DEPLOYMENT_ID>] [--fix-commit <SHA|HEAD>] [--expected-base <SHA>] [--apply <HASH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--from-promotion <ATTEMPT_ID>` | original production promotion attempt |  |
| `--from-incident <INCIDENT_ID>` | original production regression incident |  |
| `--from-comparison <COMPARISON_ID>` | completed isolated replay comparison |  |
| `--path <PATH>` | verified repair checkout for review or apply |  |
| `--status` | recover a registered repair draft and its status |  |
| `--hosted` | read or publish a saved hosted repair review |  |
| `--recover <REVIEW_ID>` | reconcile a started hosted draft submission |  |
| `--remote-branch <BRANCH>` | save a hosted review for an already-pushed verified fix |  |
| `--patch-run <ID>` | prepare draft review from a verified hosted patch |  |
| `--verify-preview <DEPLOYMENT_ID>` | check the exact private preview using the saved fixture |  |
| `--fix-commit <SHA|HEAD>` | full SHA of the committed fix or HEAD |  |
| `--expected-base <SHA>` | production branch head from the reviewed plan |  |
| `--apply <HASH>` | apply the exact reviewed plan hash |  |

Examples:

```sh
gregale release fix submit --from-incident INCIDENT_ID --path ../my-api-repair
gregale release fix submit --app my-api --from-promotion ATTEMPT_ID --path ../my-api-repair
gregale release fix submit --app my-api --from-comparison COMPARISON_ID --path ../my-api-repair
gregale release fix submit --app my-api --from-promotion ATTEMPT_ID --status
gregale release fix submit --app my-api --from-comparison COMPARISON_ID --status
gregale release fix submit --app my-api --from-comparison COMPARISON_ID --verify-preview DEPLOYMENT_ID
```

Choose one source with --from-incident, --from-promotion, or --from-comparison. Review a verified checkout with --path and apply the emitted command. Use --status to recover a registered promotion or comparison draft. For comparison repairs, verify the exact deployment with --verify-preview.

#### release fix verify

Follow an exact repair PR to its verified production response

`gregale release fix verify [--app <SLUG>] [--from-promotion <ATTEMPT_ID>] [--from-incident <INCIDENT_ID>] [--from-comparison <COMPARISON_ID>] [--tracking-url <URL>] [--promote] [--rollout <balanced>] [--check] [--yes]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug from the incident, comparison, or repair link |  |
| `--from-promotion <ATTEMPT_ID>` | the original failed promotion attempt |  |
| `--from-incident <INCIDENT_ID>` | the original regression incident ID |  |
| `--from-comparison <COMPARISON_ID>` | the verified production replay comparison |  |
| `--tracking-url <URL>` | legacy tracking URL for a repair without a saved draft |  |
| `--promote` | review and promote the staged repair |  |
| `--rollout <balanced>` | start a comparison repair at 1% and gate advancement on its original GET |  |
| `--check` | verify the original GET after an accepted promotion |  |
| `--yes` | confirm the reviewed promotion |  |

Examples:

```sh
gregale release fix verify --app my-api --from-comparison COMPARISON_ID
gregale release fix verify --from-incident INCIDENT_ID
gregale release fix verify --app my-api --from-promotion ATTEMPT_ID
```

### release event

Verify declared event handler fixtures before promotion

#### release event check

Verify declared event handler fixtures before promotion

`gregale release event check <start|status>`

##### release event check start

Start a contained event handler check

`gregale release event check start [--app <SLUG>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for a vN revision |  |

##### release event check status

Show fixture results for a release event handler check

`gregale release event check status [--app <SLUG>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for a vN revision |  |

### release event-recovery

Recover missed deliveries or failed handlers after a rollback

#### release event-recovery list

Preview recoverable receipts for a rolled-back release

`gregale release event-recovery list [--app <SLUG>] [--subscription-id <UUID>] [--executions] [--limit <N>] [--cursor <CURSOR>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug, to resolve a vN revision |  |
| `--subscription-id <UUID>` | restored subscription to check |  |
| `--executions` | preview confirmed terminal handler failures |  |
| `--limit <N>` | receipts to examine per page (default 50, maximum 100) |  |
| `--cursor <CURSOR>` | continuation cursor from the preview (also --after) |  |

#### release event-recovery apply

Approve recovery for the deliveries in a preview selection

`gregale release event-recovery apply [--app <SLUG>] --selection <TOKEN> --yes [--executions] [--idempotency-key <KEY>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug, to resolve a vN revision |  |
| `--selection <TOKEN>` | selection from the preview | required |
| `--yes` | approve the selected recovery | required |
| `--executions` | replay the selected confirmed terminal handler failures |  |
| `--idempotency-key <KEY>` | key for a separate approval of the same selection |  |

#### release event-recovery items

Show individual outcomes for a release handler recovery job

`gregale release event-recovery items [--app <SLUG>] --job <ID> [--after <POSITION>] [--limit <N>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug, to resolve a vN revision |  |
| `--job <ID>` | handler recovery job ID | required |
| `--after <POSITION>` | return items after this position |  |
| `--limit <N>` | items per page (maximum 100) |  |

### release resolve

Record a database check after a release command was lost

`gregale release resolve --note <TEXT> [--app <SLUG>] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--note <TEXT>` | what you checked in the database | required |
| `--app <SLUG>` | app slug, to resolve vN revisions |  |

Examples:

```sh
gregale release resolve v41 --app my-api --note "migration 42 applied; schema matches"
```

Use it when a release command ended without an exit code: the next release command of the scope waits for this check.

### release hide

Hide one deployment from the list

`gregale release hide [--app <SLUG>] [--dry-run] [--yes] <id|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for revision resolution |  |
| `--dry-run` | preview cleanup without changing resources |  |
| `--yes` | confirm cleanup without prompting (alias: --force) |  |

### release prune

Hide obsolete deployments older than a cutoff

`gregale release prune --app <slug> [--older-than <D>] [--dry-run] [--yes]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--older-than <D>` | cutoff age (default 168h) |  |
| `--dry-run` | preview age/status candidates without changing resources |  |
| `--yes` | confirm cleanup without prompting (alias: --force) |  |

### release reorder

Change one pending deployment&#39;s queue priority

`gregale release reorder <id>`

### release runtime

Inspect runtime identity or preview a published runtime change

`gregale release runtime [--app <SLUG>] [--target <RELEASE_ID>] <ID|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for a vN revision |  |
| `--target <RELEASE_ID>` | published runtime release to preview without applying |  |

Examples:

```sh
gregale release runtime v42 --app my-function
gregale release runtime v42 --app my-function --target RELEASE_ID --json
```

### release rollback

Restore a previous deployment, or check an exact historical rollback

`gregale release rollback [status|target|protect|check|diagnose|verify|cancel|undo|switches] [--app <SLUG>] [--interactive] [--to <deployment_id|vN>] [--last-healthy] [--expected-current <deployment_id|vN>] [--from-promotion <ATTEMPT_ID>] [--to-last-passing <DEPLOYMENT_ID>] [--from-incident <INCIDENT_ID>] [--from-comparison <COMPARISON_ID>] [--reason <TEXT>] [--yes] [--acknowledge-releases] [--restore-databases] [--verify] [--cutover-within <duration>] [--verify-before-cutover] [--undo-on-health-failure] [--verify-live-traffic] [--progressive] [--guard-regressions] [--traffic-window <duration>] [--verify-latency] [--undo-on-live-traffic-failure] [--undo-on-latency-failure] [--health-timeout <duration>] [--stabilize-for <duration>] [--consecutive-successes <count>] [--restore-plan-hash <SHA256>] [--wait] [--wait-for-recovery] [--no-wait] [--timeout <duration>] [--poll-interval <duration>] [--json] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (same as the &lt;slug&gt; positional) |  |
| `--interactive` | choose and review a historical release, confirm, and follow rollback progress |  |
| `--to <deployment_id|vN>` | target deployment id or vN revision (e.g. v41) |  |
| `--last-healthy` | require the last verified production release and stop on any blocker |  |
| `--expected-current <deployment_id|vN>` | exact completed serving deployment with --to or --last-healthy |  |
| `--from-promotion <ATTEMPT_ID>` | restore the exact predecessor recorded by this promotion and verify production |  |
| `--to-last-passing <DEPLOYMENT_ID>` | restore the exact last passing deployment from production diagnosis, with --from-promotion |  |
| `--from-incident <INCIDENT_ID>` | restore the production regression baseline and verify the recorded GET route |  |
| `--from-comparison <COMPARISON_ID>` | restore the exact predecessor of a failed comparison repair and verify its original GET |  |
| `--reason <TEXT>` | one-line reason of at most 256 bytes for a checked rollback |  |
| `--yes` | confirm the reviewed rollback |  |
| `--acknowledge-releases` | confirm the listed release commands. A code-only rollback leaves their database changes in place |  |
| `--restore-databases` | restore a copy from before the earliest affected migration and pause the app to switch to it |  |
| `--verify` | verify the restored release over public HTTP after checked code rollback |  |
| `--cutover-within <duration>` | limit time to routing, including partial stages through 100% for progressive rollback |  |
| `--verify-before-cutover` | probe the prepared revision at zero traffic before routing (requires --verify) |  |
| `--undo-on-health-failure` | start one protected undo after a confirmed production 5xx (requires --verify) |  |
| `--verify-live-traffic` | verify production route 5xx budgets after rollback (requires --verify) |  |
| `--progressive` | shift a checked request-mode rollback through 10%, 50% and 100% with health, 5xx and p95 checks (adds 10m to the default wait) |  |
| `--guard-regressions` | require healthy 5xx and p95 comparisons with the predecessor at each partial split (requires --progressive) |  |
| `--traffic-window <duration>` | allow 3m fallback windows for sparse guarded rollback traffic |  |
| `--verify-latency` | include production p95 latency budgets in live traffic verification (requires --verify) |  |
| `--undo-on-live-traffic-failure` | start one protected undo after a confirmed 5xx budget breach (requires --verify-live-traffic) |  |
| `--undo-on-latency-failure` | start one protected undo after a confirmed p95 breach (requires --progressive and --guard-regressions) |  |
| `--health-timeout <duration>` | deadline for restored app health checks (default 2m) |  |
| `--stabilize-for <duration>` | required healthy interval after rollback (default 30s) |  |
| `--consecutive-successes <count>` | minimum consecutive successful health rounds (default 3) |  |
| `--restore-plan-hash <SHA256>` | require the reviewed --restore-impact plan with --restore-databases and --acknowledge-releases |  |
| `--wait` | wait for the rollback and any automatic undo decision |  |
| `--wait-for-recovery` | follow automatic undo through live traffic verification (default timeout 20m) |  |
| `--no-wait` | return once a plain rollback is requested instead of waiting for the previous release to serve |  |
| `--timeout <duration>` | wait deadline (default 10m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale release rollback my-api --interactive
gregale release rollback my-api
gregale release rollback my-api --to v41
gregale release rollback --app my-api --to v41
gregale release rollback my-api --to v41 --expected-current v42 --wait
gregale release rollback my-api --to v41 --restore-databases
gregale release rollback --app my-api --from-promotion ATTEMPT_ID
gregale release rollback --from-incident INCIDENT_ID
gregale release rollback --app my-api --from-comparison COMPARISON_ID
```

#### release rollback status

Show, follow or cancel a rollback that restores the database

`gregale release rollback status [--cancel] [--wait] [--timeout <duration>] [--poll-interval <duration>] [--operation <UUID>] [--wait-for-recovery] [--json] <slug> <switch-id>`

| Flag | Meaning | |
|---|---|---|
| `--cancel` | cancel the switch; the app keeps its current release and database |  |
| `--wait` | follow the switch until it ends |  |
| `--timeout <duration>` | wait deadline (default 60m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--operation <UUID>` | read this rollback operation instead of a switch |  |
| `--wait-for-recovery` | follow automatic undo with --operation (default timeout 20m) |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale release rollback status my-api 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41 --wait
```

A switch can be cancelled until it starts switching the release and the bindings.

With --operation UUID in place of a switch ID, it reads a rollback operation, as `gregale rollback status` does.

#### release rollback target

List rollback targets with health evidence, protection and blockers

`gregale release rollback target <list>`

##### release rollback target list

List rollback targets with health evidence, protection and blockers

`gregale release rollback target list [<slug>] [--app <SLUG>] [--cursor <TOKEN>] [--before-revision <N>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--cursor <TOKEN>` | continuation cursor from the previous page |  |
| `--before-revision <N>` | list targets older than this revision |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale release rollback target list my-api
```

#### release rollback protect

Keep a production revision and its signed layers for up to 7 days

`gregale release rollback protect [<slug>] [--app <SLUG>] --to <deployment_id|vN> [--ttl <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--to <deployment_id|vN>` | production release to protect | required |
| `--ttl <duration>` | whole seconds from 1s through 168h (default 168h) |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale release rollback protect my-api --to v43 --ttl 168h
```

#### release rollback check

Check code and database rollback readiness without changing the app

`gregale release rollback check [<slug>] [--app <SLUG>] [--to <deployment_id|vN>] [--last-healthy] [--expected-current <deployment_id|vN>] [--restore-databases] [--progressive] [--guard-regressions] [--traffic-window <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--to <deployment_id|vN>` | release to check |  |
| `--last-healthy` | check the last verified production release |  |
| `--expected-current <deployment_id|vN>` | require this release to serve all traffic in the target scope |  |
| `--restore-databases` | use database restore readiness for the exit code (default is code rollback) |  |
| `--progressive` | estimate eligible samples at the 10% and 50% target splits for a code rollback |  |
| `--guard-regressions` | include sample requirements for the predecessor (requires --progressive) |  |
| `--traffic-window <duration>` | estimate samples for 3m fallback windows on a guarded rollback |  |
| `--json` | machine-readable output |  |

Examples:

```sh
gregale release rollback check my-api --to v41
gregale release rollback check my-api --to v41 --expected-current v43 --restore-databases --json
gregale release rollback check my-api --to v41 --progressive --guard-regressions --traffic-window 3m --json
```

Both checks are read-only. Exit zero means the selected preflight passed. A database switch still requires separate confirmation.

The progressive traffic estimate is advisory and does not affect the exit code.

#### release rollback diagnose

Inspect a code rollback or database switch and its production checks

`gregale release rollback diagnose <slug> [<switch-id>] [--operation <UUID>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | checked code rollback operation UUID |  |
| `--json` | print the receipt and verification history |  |

Examples:

```sh
gregale release rollback diagnose my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41
```

For a code rollback, use --operation with the rollback UUID. For a database rollback, supply the switch ID instead.

#### release rollback verify

Recheck failed production health without repeating a rollback

`gregale release rollback verify <slug> [<switch-id>] [--operation <UUID>] [--timeout <duration>] [--poll-interval <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | checked code rollback operation UUID |  |
| `--timeout <duration>` | wait deadline (default 12m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | print the receipt and verification history |  |

Examples:

```sh
gregale release rollback verify my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41
```

For a code rollback, use --operation with the rollback UUID. For a database rollback, supply the switch ID instead.

#### release rollback cancel

Cancel a pending checked rollback, including a partial traffic split

`gregale release rollback cancel <slug> --operation <UUID> [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | pending checked rollback UUID | required |
| `--json` | print the cancellation receipt |  |

Examples:

```sh
gregale release rollback cancel my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41
```

#### release rollback undo

Reverse one checked app rollback within its undo window

`gregale release rollback undo <slug> --operation <UUID> [--dry-run] [--cutover-within <duration>] [--verify] [--verify-before-cutover] [--wait] [--timeout <duration>] [--poll-interval <duration>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--operation <UUID>` | original checked rollback operation UUID | required |
| `--dry-run` | preview the exact reverse move without changing traffic |  |
| `--cutover-within <duration>` | expire the undo if routing has not started within this duration |  |
| `--verify` | verify production after the undo |  |
| `--verify-before-cutover` | probe the prepared revision at zero traffic (requires --verify) |  |
| `--wait` | wait for routing and any requested health checks |  |
| `--timeout <duration>` | request and wait deadline (default 10m) |  |
| `--poll-interval <duration>` | poll interval (default 2s) |  |
| `--json` | print the preview or operation receipt |  |

Examples:

```sh
gregale release rollback undo my-api --operation 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41 --dry-run
```

Requires the original rollout to still serve all production traffic. Databases stay unchanged. Each rollback allows one accepted undo.

#### release rollback switches

List rollbacks that restored or are restoring the database

`gregale release rollback switches [--json] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--json` | machine-readable output |  |

### release alias

Manage stable named URLs for immutable deployments

#### release alias list

List deployment aliases for an app

`gregale release alias list [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; defaults to the linked project |  |

#### release alias set

Point an alias at an exact deployment revision

`gregale release alias set [--app <SLUG>] --name <NAME> --release <ID|vN>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; defaults to the linked project |  |
| `--name <NAME>` | lowercase DNS-label alias name | required |
| `--release <ID|vN>` | deployment ID or app revision (vN) (also --deployment) | required |

#### release alias delete

Remove an alias without deleting its deployment

`gregale release alias delete [--app <SLUG>] --name <NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; defaults to the linked project |  |
| `--name <NAME>` | lowercase DNS-label alias name | required |

### release contract

run · resolve

#### release contract run

Run planned schema cleanup after retained versions and work drain

`gregale release contract run [--request-id <ID>] [--generation <N>] ATTEMPT_ID`

| Flag | Meaning | |
|---|---|---|
| `--request-id <ID>` | reuse this contract identity after an ambiguous response |  |
| `--generation <N>` | require this inspected checkpoint generation |  |

#### release contract resolve

Record checks and a verified roll-forward after failed cleanup

`gregale release contract resolve [--replacement-attempt <ID>] [--task-id <ID>] [--generation <N>] [--request-id <ID>] [--evidence-hash <SHA256>] [--database-state-checked] [--execution-quiescent] ATTEMPT_ID`

| Flag | Meaning | |
|---|---|---|
| `--replacement-attempt <ID>` | verified corrected deployment attempt |  |
| `--task-id <ID>` | inspected original cleanup task |  |
| `--generation <N>` | inspected cleanup generation |  |
| `--request-id <ID>` | reuse after a lost recovery response |  |
| `--evidence-hash <SHA256>` | SHA256 of private SQL/execution evidence |  |
| `--database-state-checked` | attest database inspection/repair |  |
| `--execution-quiescent` | attest original cleanup execution has stopped |  |

### release canary

Advance canary stages, check their gates, or simulate a preset

#### release canary advance

Advance one observed stage with an optional audited profiling override

`gregale release canary advance [--expected-step <N>] [--profile-policy-revision <REV>] [--profile-override-reason <TEXT>] <deployment-id>`

| Flag | Meaning | |
|---|---|---|
| `--expected-step <N>` | current canary_step, counted from 0 (timeline step 3 of 4 is 2) |  |
| `--profile-policy-revision <REV>` | current policy revision for an explicit override |  |
| `--profile-override-reason <TEXT>` | audited reason for overriding only the profiling gate |  |

#### release canary simulate

Estimate per-stage canary success from the last hour

`gregale release canary simulate [--canary-preset <PRESET>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--canary-preset <PRESET>` | canary ladder preset | one of `slow` · `balanced` · `aggressive` · `1-10-50-100` · `adaptive` |

### release traffic

Split traffic between an app&#39;s deployments

#### release traffic set

Set the traffic split for a deployment

`gregale release traffic set [--app <SLUG>] --release <ID> --percent <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; only needed to resolve a vN revision outside a linked project |  |
| `--release <ID>` | deployment id or vN revision to set the traffic split on (also --deployment) | required |
| `--percent <N>` | traffic weight in [0, 100]; -1 = unset (server default 100) | required |

Examples:

```sh
gregale release traffic set my-api --release v7 --percent 30
gregale release traffic set --app my-api --release v7 --percent 30
```

#### release traffic promote

Promote a live deployment to 100% production traffic

`gregale release traffic promote [--app <SLUG>] [--release <ID>] [--from-pr <URL>] [--from-preview-comparison <URL>] [--path <PATH>] [--rollout <PRESET>] [--resume <PLAN>] [--yes] [--at <WHEN>] [--release-notify <CHANNEL,...>] [--if-serving <ID>] [--verify-production] [--max-event-loss <N>] [--event-history-from <RFC3339>] [--event-history-until <RFC3339>] [--event-history-limit <N>] [--require-bindings] [--max-verification-age <DURATION>] [--allow-unsupported] [--require-application-ack] [--route-removal-mode <MODE>] [--route-readiness <PATH>] [--route-mapping <PATH>] [--route-owner-approval <PATH>] [--route-evidence-max-age <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug; only needed to resolve a vN revision outside a linked project |  |
| `--release <ID>` | deployment id or vN revision to promote (also --deployment) |  |
| `--from-pr <URL>` | review the staged production candidate from a GitHub PR URL |  |
| `--from-preview-comparison <URL>` | review the passing staged route from a saved preview comparison |  |
| `--path <PATH>` | confirm the original GET path from the saved comparison |  |
| `--rollout <PRESET>` | start a saved preview comparison at 1% with the balanced preset | one of `balanced` |
| `--resume <PLAN>` | resume the original pull request promotion plan |  |
| `--yes` | confirm the reviewed pull request promotion |  |
| `--at <WHEN>` | start the release&#39;s rollout at this time instead of now: +2h, 09:00, &#34;2026-10-22 09:00&#34; (local) or RFC 3339 |  |
| `--release-notify <CHANNEL,...>` | Slack or email channels told when the scheduled release starts or cannot start (with --at) |  |
| `--if-serving <ID>` | require this deployment id or vN revision to remain at 100% traffic |  |
| `--verify-production` | verify the exact release on the canonical production URL. Requires --app, --if-serving, and a public HTTP app in the default production scope |  |
| `--max-event-loss <N>` | enforce an event loss budget at immediate production cutover |  |
| `--event-history-from <RFC3339>` | inclusive acceptance timestamp for the cutover check |  |
| `--event-history-until <RFC3339>` | exclusive acceptance timestamp for the cutover check |  |
| `--event-history-limit <N>` | bound the retained-event scan (default 50, maximum 100) |  |
| `--require-bindings` | enforce a bindings check at the server&#39;s traffic write |  |
| `--max-verification-age <DURATION>` | maximum probe age (default 10m); requires --require-bindings |  |
| `--allow-unsupported` | waive unsupported queue/outbound probes; requires --require-bindings |  |
| `--require-application-ack` | require current application acknowledgements; requires --require-bindings |  |
| `--route-removal-mode <MODE>` | opt-in CLI gate: report or enforce; requires --app and --if-serving | one of `report` · `enforce` |
| `--route-readiness <PATH>` | readiness JSON for the serving deployment |  |
| `--route-mapping <PATH>` | reviewed successor mapping JSON |  |
| `--route-owner-approval <PATH>` | owner attestation bound to this exact change |  |
| `--route-evidence-max-age <DURATION>` | maximum evidence age (default and maximum 72h) |  |

Examples:

```sh
gregale release traffic promote my-api --release v7
gregale release traffic promote --app my-api --release v7 --if-serving v6
gregale release traffic promote --app my-api --release v7 --if-serving v6 --verify-production
gregale release traffic promote --app my-api --release v7 --at 09:00
gregale release traffic promote --from-pr https://github.com/OWNER/REPO/pull/42 --app my-api
```

#### release traffic verify

Resume verification for a guarded production promotion

`gregale release traffic verify --app <SLUG> --attempt <ID> [--predecessor]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--attempt <ID>` | guarded promotion attempt ID | required |
| `--predecessor` | verify the predecessor after guarded rollback |  |

Use the attempt ID printed before the traffic write. A verified result means the gateway attributed a 2xx response to the expected deployment.

Failed means the gateway proved a different deployment responded or the expected deployment returned a non-2xx response. Retry unavailable with the same attempt. Superseded means the selected release had moved away from 100% traffic when checked.

The result records its check time. Review the guarded rollback command after an attributed failure, then use --predecessor to verify the restored release on the same URL and path.

#### release traffic status

Show live deployment traffic weights for an app

`gregale release traffic status <slug>`

#### release traffic rollback

Undo a traffic split: all traffic back to the earlier release

`gregale release traffic rollback [--app <SLUG>] [--env <SCOPE>] [--to <ID>] [--reason <TEXT>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--env <SCOPE>` | environment whose split to undo |  |
| `--to <ID>` | release to give all traffic; default: the largest share |  |
| `--reason <TEXT>` | reason recorded when a canary rollout is aborted |  |

Examples:

```sh
gregale release traffic rollback my-api
gregale release traffic rollback my-api --to v6
```

It acts on one environment: --env, or the only one the app is live in.

While a canary rollout runs there, this aborts it, as gregale rollouts recover --action abort does.

Otherwise the release with the largest share of the split gets 100%; --to names another live release, and a tie needs it.

It refuses if the traffic changes between reading and writing; run it again after checking release traffic status.

When one release already serves everything, use gregale rollback to go back to an earlier one.

### release automation

Read or control automatic promotion of checked production releases

#### release automation status

Show the policy and latest automatic promotion status

`gregale release automation status [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked app) |  |

#### release automation enable

Enable automatic promotion for newly staged releases

`gregale release automation enable [--app <SLUG>] [--rollout <STRATEGY>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked app) |  |
| `--rollout <STRATEGY>` | rollout strategy (direct or balanced) |  |

#### release automation disable

Turn off automatic promotion

`gregale release automation disable [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked app) |  |

#### release automation resume

Resume after rollback for newly staged releases

`gregale release automation resume [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked app) |  |

### release checks

Configure the required GitHub jobs for staged production deployments

#### release checks get

Show the app&#39;s deployment checks

`gregale release checks get [--app <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |

#### release checks set

Replace the required jobs

`gregale release checks set [--app <SLUG>] [--check <WORKFLOW:JOB>] [--expected-revision <REV>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--check <WORKFLOW:JOB>` | required GitHub job (repeatable) |  |
| `--expected-revision <REV>` | current policy revision |  |

#### release checks clear

Clear the app&#39;s required jobs

`gregale release checks clear [--app <SLUG>] [--expected-revision <REV>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug |  |
| `--expected-revision <REV>` | current policy revision |  |

#### release checks retry

Review, apply, or resume a failed deployment check retry

`gregale release checks retry [--check <WORKFLOW:JOB>] [--retry <ID>] [--apply] <deployment-id>`

| Flag | Meaning | |
|---|---|---|
| `--check <WORKFLOW:JOB>` | review the named configured job |  |
| `--retry <ID>` | resume a retry receipt |  |
| `--apply` | apply the saved retry review |  |

### release open

Open an exact PR preview or saved rebuild from a link

`gregale release open [--rebuild <ID>] [--follow] [--timeout <DURATION>] <url>`

| Flag | Meaning | |
|---|---|---|
| `--rebuild <ID>` | choose one of the matching rebuilds |  |
| `--follow` | follow the selected release (also --watch) |  |
| `--timeout <DURATION>` | maximum watch duration (default 10m) |  |

Examples:

```sh
gregale release open https://github.com/owner/repo/pull/42
gregale release open RELEASE_URL --rebuild REBUILD_ID --watch
```

### release stop

Stop serving a standalone app&#39;s non-production scope

`gregale release stop --env <SCOPE> [--scope <SCOPE>] [--yes] <app>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | the scope to stop (staging, qa, ...) | required |
| `--scope <SCOPE>` | alias for --env |  |
| `--yes` | confirm the stop |  |

Examples:

```sh
gregale release stop my-api --env staging
```

### release rebuild

Review, apply or resume a GitHub rebuild without routing traffic

`gregale release rebuild [--cache <reuse|bypass>] [--rebuild <ID>] [--apply] [--follow] [--timeout <DURATION>] <deployment-id>`

| Flag | Meaning | |
|---|---|---|
| `--cache <reuse|bypass>` | review build cache mode (default reuse) |  |
| `--rebuild <ID>` | open the exact rebuild receipt |  |
| `--apply` | apply the saved rebuild review |  |
| `--follow` | follow the receipt through its exact build and staged checks (also --watch) |  |
| `--timeout <DURATION>` | maximum watch duration (default 10m) |  |

Examples:

```sh
gregale release rebuild DEPLOYMENT_ID --cache bypass
gregale release rebuild DEPLOYMENT_ID --rebuild REBUILD_ID --apply
```

### release follow

Follow a GitHub commit to its exact production or preview deployment

`gregale release follow [--preview] [--verify] [--repo <REPO>] [--logs] [--build-id <ID>] [--after-seq <SEQ>] [--app <SLUG>] [--commit <SHA>] [--branch <BRANCH>] [--release <ID>] [--run-id <ID>] [--run-attempt <N>] [--deploy-run-id <ID>] [--deploy-run-attempt <N>] [--no-wait] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--preview` | follow a GitHub pull request preview |  |
| `--verify` | verify the exact response on the canonical production URL |  |
| `--repo <REPO>` | GitHub repository for --preview (defaults to origin) |  |
| `--logs` | follow exact preview build output |  |
| `--build-id <ID>` | pinned build ID for --logs |  |
| `--after-seq <SEQ>` | resume build output after this sequence |  |
| `--app <SLUG>` | app slug (defaults to the linked app for production) |  |
| `--commit <SHA>` | full commit SHA (defaults to local HEAD) |  |
| `--branch <BRANCH>` | production push branch (defaults to the app&#39;s production branch) |  |
| `--release <ID>` | resume with the exact deployment ID (also --deployment) |  |
| `--run-id <ID>` | resume a GitHub Actions run with --run-attempt |  |
| `--run-attempt <N>` | resume the exact attempt of --run-id |  |
| `--deploy-run-id <ID>` | pin a downstream deploy run after selecting its CI run |  |
| `--deploy-run-attempt <N>` | resume the exact attempt of --deploy-run-id |  |
| `--no-wait` | read one snapshot |  |
| `--timeout <DURATION>` | maximum wait (default 10m) |  |

Examples:

```sh
gregale release follow
gregale release follow --verify
gregale release follow --preview --logs
gregale release follow --preview --repo owner/repo --commit SHA --no-wait
```


## preview

Manage pull-request preview environments

`gregale preview [<subcommand>]`

### preview first

Review and verify the first private preview of a GitHub repo or PR

`gregale preview first [run] [--source-root <DIR>] [--start-command <CMD>] [--check-path <PATH>] [--resume <OPERATION_ID>] [--yes] [--enable-previews] [--stage-production] [--activate-production] [--activation-review <TOKEN>] [--track-production] [--tracking-review <TOKEN>] [--follow-commit <SHA>] [--follow-deployment <ID>] [--enable-repository-previews] [GITHUB_URL]`

| Flag | Meaning | |
|---|---|---|
| `--source-root <DIR>` | repository-relative app directory |  |
| `--start-command <CMD>` | start command to pin when the repository has none Gregale can trust |  |
| `--check-path <PATH>` | application GET path to verify |  |
| `--resume <OPERATION_ID>` | operation ID from the review |  |
| `--yes` | submit the reviewed preview, production stage, or activation |  |
| `--enable-previews` | enable automatic private previews for this pull request |  |
| `--stage-production` | review or resume the first zero-traffic production build from the verified repository preview |  |
| `--activate-production` | review or resume public activation of the exact staged production build |  |
| `--activation-review <TOKEN>` | review token required when approving public activation |  |
| `--track-production` | review or follow production branch tracking after verified activation |  |
| `--tracking-review <TOKEN>` | review token required when approving production branch tracking |  |
| `--follow-commit <SHA>` | full SHA of a production push to inspect |  |
| `--follow-deployment <ID>` | deployment ID to pin when following a production push |  |
| `--enable-repository-previews` | enable private previews on future pull requests into the reviewed base branch |  |

Examples:

```sh
gregale preview first run --check-path /ready https://github.com/acme/api
gregale preview first run --check-path /ready https://github.com/acme/api/pull/42
gregale preview first run --resume OPERATION_ID --yes
gregale preview first run --resume OPERATION_ID
gregale preview first run --resume OPERATION_ID --enable-previews
gregale preview first run --resume OPERATION_ID --enable-repository-previews
gregale preview first run --resume OPERATION_ID --activate-production
gregale preview first run --resume OPERATION_ID --activate-production --activation-review TOKEN --yes
```

#### preview first run

Review and verify the first private preview of a GitHub repo or PR

`gregale preview first run [--source-root <DIR>] [--start-command <CMD>] [--check-path <PATH>] [--resume <OPERATION_ID>] [--yes] [--enable-previews] [--stage-production] [--activate-production] [--activation-review <TOKEN>] [--track-production] [--tracking-review <TOKEN>] [--follow-commit <SHA>] [--follow-deployment <ID>] [--enable-repository-previews] [GITHUB_URL]`

| Flag | Meaning | |
|---|---|---|
| `--source-root <DIR>` | repository-relative app directory |  |
| `--start-command <CMD>` | start command to pin when the repository has none Gregale can trust |  |
| `--check-path <PATH>` | application GET path to verify |  |
| `--resume <OPERATION_ID>` | operation ID from the review |  |
| `--yes` | submit the reviewed preview, production stage, or activation |  |
| `--enable-previews` | enable automatic private previews for this pull request |  |
| `--stage-production` | review or resume the first zero-traffic production build from the verified repository preview |  |
| `--activate-production` | review or resume public activation of the exact staged production build |  |
| `--activation-review <TOKEN>` | review token required when approving public activation |  |
| `--track-production` | review or follow production branch tracking after verified activation |  |
| `--tracking-review <TOKEN>` | review token required when approving production branch tracking |  |
| `--follow-commit <SHA>` | full SHA of a production push to inspect |  |
| `--follow-deployment <ID>` | deployment ID to pin when following a production push |  |
| `--enable-repository-previews` | enable private previews on future pull requests into the reviewed base branch |  |

Examples:

```sh
gregale preview first run --check-path /ready https://github.com/acme/api
gregale preview first run --check-path /ready https://github.com/acme/api/pull/42
gregale preview first run --resume OPERATION_ID --yes
gregale preview first run --resume OPERATION_ID
gregale preview first run --resume OPERATION_ID --enable-previews
gregale preview first run --resume OPERATION_ID --enable-repository-previews
gregale preview first run --resume OPERATION_ID --activate-production
gregale preview first run --resume OPERATION_ID --activate-production --activation-review TOKEN --yes
```

### preview build

Replay a recorded npm build failure or build the repair

#### preview build check

Replay a recorded npm build failure or build the repair

`gregale preview build check [--path <PATH>] [--fix] <release-url>`

| Flag | Meaning | |
|---|---|---|
| `--path <PATH>` | repair checkout directory (default current directory) |  |
| `--fix` | require the build to succeed on the repaired working tree |  |

### preview route

Verify a captured GET on an exact preview or staged merge release

#### preview route compare

Verify a captured GET on an exact preview or staged merge release

`gregale preview route compare [--target <URL>] [--path <PATH>] [--check-staged <UUID>] <evidence-link|comparison-link>`

| Flag | Meaning | |
|---|---|---|
| `--target <URL>` | exact fix deployment dashboard link |  |
| `--path <PATH>` | confirm the original app-relative GET path |  |
| `--check-staged <UUID>` | exact staged production deployment ID from the saved comparison |  |

Examples:

```sh
gregale preview route compare "$EVIDENCE_URL" --target "$FIX_RELEASE_URL" --path /catalog
gregale --json preview compare-route "$COMPARISON_URL"
gregale preview route compare "$COMPARISON_URL" --check-staged "$DEPLOYMENT_ID" --path /catalog
```

### preview browser

require · retry

#### preview browser require

Make a passing advisory browser check required for the project

`gregale preview browser require --browser-check <UUID> <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--browser-check <UUID>` | exact passing advisory browser check | required |

Review the run in preview show first. The check must pass on the current PR head and its exact selected releases.

#### preview browser retry

Review, apply, or track an exact preview browser job retry

`gregale preview browser retry [--retry <UUID>] [--apply] <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--retry <UUID>` | review or receipt ID |  |
| `--apply` | apply the reviewed retry selected by --retry |  |

Without --retry, review the current failed or cancelled job. Reopen the same receipt to recover the resulting attempt if the response was lost.

### preview fix

submit · track · verify

#### preview fix submit

Review, push and track a committed PR preview fix

`gregale preview fix submit [--path <PATH>] [--browser-check <UUID>] [--fix-commit <SHA|HEAD>] [--expected-head <SHA>] [--publish-comparison] [--apply <HASH>] <failed-release-url-or-preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--path <PATH>` | repair checkout (default current directory) |  |
| `--browser-check <UUID>` | submit a passing local repair for this exact failed browser check |  |
| `--fix-commit <SHA|HEAD>` | full SHA of the committed fix (default HEAD) |  |
| `--expected-head <SHA>` | exact PR head from the reviewed plan |  |
| `--publish-comparison` | include publication to the existing GitHub preview check after verification |  |
| `--apply <HASH>` | apply the exact reviewed plan |  |

The default shows the plan. The approved command pushes one fast-forward update and returns a tracking link for the exact fix commit. Uses the GitHub CLI to read the PR and local Git HTTPS credentials to push.

With --publish-comparison in the approved plan, Gregale publishes in the background after verification. Reopen the tracking link for publication status.

#### preview fix track

Track a pushed PR preview fix and reopen its exact verification

`gregale preview fix track [--fix-commit <SHA|HEAD>] [--path <PATH>] <failed-release-or-tracking-url>`

| Flag | Meaning | |
|---|---|---|
| `--fix-commit <SHA|HEAD>` | full SHA of the pushed fix or HEAD from the repair checkout |  |
| `--path <PATH>` | repair checkout for --fix-commit HEAD (default current directory) |  |

Register a pushed fix using its failed release link and --fix-commit. Open the tracking link with this command to read the pinned fix comparison.

#### preview fix verify

Compare recorded checks or builds for a failed preview and its fix

`gregale preview fix verify [--failed-deployment <UUID>] [--failed-browser-check <UUID>] [--fix-commit <SHA>] [--fix-deployment <UUID>] [--fix-browser-check <UUID>] [--wait] [--wait-for-fix] [--timeout <SECONDS|DURATION>] <preview-slug-or-review-url>`

| Flag | Meaning | |
|---|---|---|
| `--failed-deployment <UUID>` | exact failed deployment when using a preview slug |  |
| `--failed-browser-check <UUID>` | exact failed required browser check |  |
| `--fix-commit <SHA>` | full fix commit SHA, optional with a comparison link |  |
| `--fix-deployment <UUID>` | exact fix deployment from a previous comparison |  |
| `--fix-browser-check <UUID>` | exact fix browser check from a previous comparison |  |
| `--wait` | wait for GitHub to acknowledge an already queued publication |  |
| `--wait-for-fix` | wait for the fix commit&#39;s deployment and compare its recorded check |  |
| `--timeout <SECONDS|DURATION>` | wait limit (default 30s, maximum 10m) |  |

Reads the stored checks without sending requests to either deployment.

Reuse recheck from --json to compare the same releases after the PR advances. A fix wait returns its latest selectors on timeout or interrupt.

### preview create

Create and deploy a pull-request preview from a GitHub ref

`gregale preview create [--app <slug>] --repo <OWNER/NAME> --ref <REF> --pr-number <N> [--ttl-hours <HOURS>] [--wait] [--no-wait] [--timeout <SECONDS>] [--idempotency-key <KEY>] [--open]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | parent app slug (defaults to the linked app) |  |
| `--repo <OWNER/NAME>` | GitHub repository OWNER/NAME | required |
| `--ref <REF>` | branch, tag, or commit SHA | required |
| `--pr-number <N>` | pull-request number | required |
| `--ttl-hours <HOURS>` | preview lease in hours (default 168) |  |
| `--wait` | wait for the deployment to become live (default) |  |
| `--no-wait` | return after the deployment is queued |  |
| `--timeout <SECONDS>` | deployment wait timeout in seconds |  |
| `--idempotency-key <KEY>` | stable retry key |  |
| `--open` | open the preview URL after a successful create |  |

Examples:

```sh
gregale preview create --app my-api --repo acme/my-api --ref feature/cache --pr-number 42 --open
gregale preview create --app my-api --repo acme/my-api --ref feature/cache --pr-number 42 --no-wait
```

### preview list

List pull-request and developer previews (defaults to the linked app)

`gregale preview list [--app <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | parent app slug |  |

Examples:

```sh
gregale preview list --app my-api
gregale preview list
```

### preview get

Inspect preview diagnosis and review feedback

`gregale preview get [--pr <NUMBER>] [--app <SLUG>] [--production] [<preview-slug-or-pr-url>]`

| Flag | Meaning | |
|---|---|---|
| `--pr <NUMBER>` | pull request number of a GitHub-managed app preview |  |
| `--app <SLUG>` | parent app for --pr or a GitHub PR URL (defaults to the linked app) |  |
| `--production` | follow the pull request to its staged production release |  |

Examples:

```sh
gregale preview get --pr 42
gregale preview get https://github.com/OWNER/REPO/pull/42 --app my-api
```

### preview report

Review route changes, gateway rule drift and test evidence

`gregale preview report [--format <FORMAT>] [--since <DURATION>] [--customer-details] [--baseline-deployment <ID>] [--test-report <PATH>] [--source-impact <PATH>] [--requirements <PATH>] [--fail-on-breaking] [--fail-on-request-breaking] [--fail-on-security-regression] [--fail-on-policy-drift] [--fail-on-incomplete] [--fail-on-requirements] [--route-removal-mode <MODE>] [--route-readiness <PATH>] [--route-mapping <PATH>] [--route-owner-approval <PATH>] [--route-evidence-max-age <DURATION>] <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--format <FORMAT>` | report format: text or markdown (or use --json) |  |
| `--since <DURATION>` | traffic lookback duration (default 24h) |  |
| `--customer-details` | include observed consumer and tenant IDs in the report |  |
| `--baseline-deployment <ID>` | explicit parent deployment ID |  |
| `--test-report <PATH>` | JSON receipts from gregale test |  |
| `--source-impact <PATH>` | route impact report from gregale api route impact |  |
| `--requirements <PATH>` | versioned route requirements YAML or JSON file |  |
| `--fail-on-breaking` | exit 1 for known response-contract breaks |  |
| `--fail-on-request-breaking` | exit 1 for known request-contract restrictions |  |
| `--fail-on-security-regression` | exit 1 for known reductions in declared authentication requirements |  |
| `--fail-on-policy-drift` | exit 1 for changed or incomplete route rule policy comparison |  |
| `--fail-on-incomplete` | exit 1 when evidence is missing or needs review |  |
| `--fail-on-requirements` | exit 1 for violated or unknown route requirements |  |
| `--route-removal-mode <MODE>` | CLI removal gate: report (default) or enforce | one of `report` · `enforce` |
| `--route-readiness <PATH>` | migration readiness JSON for the serving production deployment |  |
| `--route-mapping <PATH>` | reviewed successor mapping JSON |  |
| `--route-owner-approval <PATH>` | owner attestation bound to this exact change and evidence |  |
| `--route-evidence-max-age <DURATION>` | maximum route evidence age (default and maximum 72h) |  |

Examples:

```sh
gregale preview report pr-42-my-api
gregale preview report pr-42-my-api --format markdown --fail-on-breaking
gregale preview report pr-42-my-api --test-report results.json --json
gregale preview report pr-42-my-api --source-impact impact.json --test-report results.json --format markdown
gregale preview report pr-42-my-api --fail-on-request-breaking --format markdown
gregale preview report pr-42-my-api --fail-on-policy-drift --format markdown
```

Includes available test and traffic evidence.

### preview review

Review route risk across multiple app previews in one release

`gregale preview review [--format <FORMAT>] [--since <DURATION>] [--customer-details] [--baseline-deployment <PREVIEW=ID>] [--test-report <PREVIEW=PATH>] [--source-impact <PREVIEW=PATH>] [--requirements <PREVIEW=PATH>] [--fail-on-breaking] [--fail-on-request-breaking] [--fail-on-security-regression] [--fail-on-policy-drift] [--fail-on-incomplete] [--fail-on-requirements] <preview-slug>...`

| Flag | Meaning | |
|---|---|---|
| `--format <FORMAT>` | report format: text or markdown (or use --json) |  |
| `--since <DURATION>` | traffic lookback duration (default 24h) |  |
| `--customer-details` | include observed consumer and tenant IDs in each app report |  |
| `--baseline-deployment <PREVIEW=ID>` | explicit parent deployment as PREVIEW=ID; repeat per preview |  |
| `--test-report <PREVIEW=PATH>` | test receipts as PREVIEW=PATH; repeat per preview |  |
| `--source-impact <PREVIEW=PATH>` | route impact report as PREVIEW=PATH; repeat per preview |  |
| `--requirements <PREVIEW=PATH>` | route requirements as PREVIEW=PATH; repeat per preview |  |
| `--fail-on-breaking` | exit 1 if any app has known response-contract breaks |  |
| `--fail-on-request-breaking` | exit 1 if any app has known request restrictions |  |
| `--fail-on-security-regression` | exit 1 if any app reduces declared authentication requirements |  |
| `--fail-on-policy-drift` | exit 1 if any app has changed or incomplete route policy comparison |  |
| `--fail-on-incomplete` | exit 1 if any app report is unavailable or needs review |  |
| `--fail-on-requirements` | exit 1 unless every app has satisfied route requirements |  |

Examples:

```sh
gregale preview review pr-42-api pr-42-worker --format markdown
gregale preview review pr-42-api pr-42-worker --source-impact pr-42-api=api-impact.json --source-impact pr-42-worker=worker-impact.json --json
gregale preview review pr-42-api pr-42-worker --test-report pr-42-api=api-tests.json --fail-on-breaking --fail-on-incomplete
```

### preview customers

Build customer impact rosters and track route migrations

`gregale preview customers [track|progress|migration] --report <PATH> [--by <consumer|tenant>] [--format <FORMAT>] [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--report <PATH>` | preview report or multi-app release review JSON with --customer-details | required |
| `--by <consumer|tenant>` | group by consumer (app scoped) or tenant (account scoped; default consumer) | one of `consumer` · `tenant` |
| `--format <FORMAT>` | text, Markdown, or CSV output (default text; --json emits machine-readable JSON) | one of `text` · `markdown` · `csv` |
| `--out <PATH>` | write a machine-readable roster to a new JSON file |  |

Examples:

```sh
gregale preview customers --report route-report.json --by consumer --format markdown
gregale preview customers --report release-review.json --by tenant --format csv
gregale preview customers track --roster customer-roster.json --mapping route-successors.json --release checkout=00000000-0000-4000-8000-000000000001
```

#### preview customers track

Compare a saved cohort with current route-customer telemetry

`gregale preview customers track --roster <PATH> --mapping <PATH> --release <APP=ID>... [--since <DURATION>] [--format <FORMAT>] [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--roster <PATH>` | version 1 customer roster JSON produced by preview customers | required |
| `--mapping <PATH>` | version 1 explicit old-to-successor route mapping JSON | required |
| `--release <APP=ID>` | immutable current deployment as APP=ID; repeat for each app (also --deployment) | required |
| `--since <DURATION>` | post-release observation window (duration or RFC3339 timestamp; default 14d) |  |
| `--format <FORMAT>` | text, Markdown, or CSV output (default text; --json emits machine-readable JSON) | one of `text` · `markdown` · `csv` |
| `--out <PATH>` | write the full machine-readable tracker to a new JSON file |  |

Examples:

```sh
gregale preview customers track --roster customer-roster.json --mapping route-successors.json --release checkout=00000000-0000-4000-8000-000000000001 --since 14d --format markdown
```

#### preview customers progress

Measure old-route traffic and customer migration progress

`gregale preview customers progress --snapshot <PATH>... [--grace-period <DURATION>] [--min-windows <COUNT>] [--max-staleness <DURATION>] [--format <FORMAT>] [--out <PATH>] [--fail-on-incomplete] [--fail-on-not-ready]`

| Flag | Meaning | |
|---|---|---|
| `--snapshot <PATH>` | saved route customer tracker JSON; repeat for each observation window | required |
| `--grace-period <DURATION>` | minimum continuous zero-traffic period before owner review (default 30d) |  |
| `--min-windows <COUNT>` | minimum distinct complete observation windows (default 2) |  |
| `--max-staleness <DURATION>` | maximum age of the latest telemetry watermark (default 72h) |  |
| `--format <FORMAT>` | text or Markdown output (default text; --json emits machine-readable JSON) | one of `text` · `markdown` |
| `--out <PATH>` | write the full machine-readable progress report to a new JSON file |  |
| `--fail-on-incomplete` | exit 1 when evidence is incomplete |  |
| `--fail-on-not-ready` | exit 1 unless every route is ready for owner review |  |

Examples:

```sh
gregale preview customers progress --snapshot migration-week-1.json --snapshot migration-week-2.json --grace-period 30d --format markdown
```

Across saved tracker windows.

#### preview customers migration

Join contract compatibility with customer cutover evidence

`gregale preview customers migration <review|diff>`

##### preview customers migration review

Review contract compatibility and per-customer migration

`gregale preview customers migration review --contract-review <PATH> --snapshot <PATH>... [--grace-period <DURATION>] [--min-windows <COUNT>] [--max-staleness <DURATION>] [--format <FORMAT>] [--out <PATH>] [--fail-on-breaking] [--fail-on-incomplete] [--fail-on-not-ready]`

| Flag | Meaning | |
|---|---|---|
| `--contract-review <PATH>` | version 1 JSON from gregale api route migration review | required |
| `--snapshot <PATH>` | saved route customer tracker JSON; repeat for each observation window | required |
| `--grace-period <DURATION>` | minimum continuous zero-traffic period before owner review (default 30d) |  |
| `--min-windows <COUNT>` | minimum distinct complete observation windows (default 2) |  |
| `--max-staleness <DURATION>` | maximum age of the latest telemetry watermark (default 72h) |  |
| `--format <FORMAT>` | text, Markdown, or prioritized CSV action queue (default text; --json emits machine-readable JSON) | one of `text` · `markdown` · `csv` |
| `--out <PATH>` | write the full machine-readable cutover review to a new JSON file |  |
| `--fail-on-breaking` | exit 1 when any mapped successor has a declared breaking change |  |
| `--fail-on-incomplete` | exit 1 when contract or telemetry evidence is incomplete |  |
| `--fail-on-not-ready` | exit 1 unless every route is ready for owner review |  |

Examples:

```sh
gregale preview customers migration review --contract-review migration-review.json --snapshot migration-week-1.json --snapshot migration-week-2.json --grace-period 30d --format markdown
gregale preview customers migration review --contract-review migration-review.json --snapshot migration-week-1.json --snapshot migration-week-2.json --format csv
```

##### preview customers migration diff

Compare customer migration evidence between two cutover reviews

`gregale preview customers migration diff --before <PATH> --after <PATH> [--format <FORMAT>] [--out <PATH>] [--fail-on-regression]`

| Flag | Meaning | |
|---|---|---|
| `--before <PATH>` | previous version 1 customer migration cutover review JSON | required |
| `--after <PATH>` | current version 1 customer migration cutover review JSON | required |
| `--format <FORMAT>` | text, Markdown, or CSV output (default text; --json emits machine-readable JSON) | one of `text` · `markdown` · `csv` |
| `--out <PATH>` | write the machine-readable migration diff to a new JSON file |  |
| `--fail-on-regression` | exit 1 when confirmed customer migration regressions are found |  |

Examples:

```sh
gregale preview customers migration diff --before migration-last-week.json --after migration-today.json --fail-on-regression --format markdown
```

### preview wait

Wait for a preview deployment to become ready

`gregale preview wait [--commit <SHA>] [--progress] [--open] [--timeout <SECONDS|DURATION>] <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--commit <SHA>` | wait until the preview serves this commit (a full or abbreviated SHA), such as the pull request&#39;s head |  |
| `--progress` | print deployment transitions while waiting |  |
| `--open` | open the preview URL after it becomes ready |  |
| `--timeout <SECONDS|DURATION>` | maximum wait (seconds, or a duration such as 10m) |  |

Examples:

```sh
gregale preview wait pr-42-my-api --progress --open
```

### preview verify

Check an application response from the exact PR preview head

`gregale preview verify --head <SHA> [--release <UUID>] [--path <PATH>] <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--head <SHA>` | full pull request head SHA | required |
| `--release <UUID>` | require this exact deployment even if the same head was rebuilt (also --deployment) |  |
| `--path <PATH>` | app-relative GET path (default /) |  |

### preview checkout

Prepare a repair checkout for a PR preview release or browser run

`gregale preview checkout --path <PATH> [--source <PATH>] [--fetch] [--reproduce] [--env-file <PATH>] [--browser-check <UUID>] [--check-fix] [--workload <APP>] <release-url-or-preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--path <PATH>` | directory for the repair checkout | required |
| `--source <PATH>` | local source checkout (default current directory) |  |
| `--fetch` | fetch the recorded commit from GitHub if it is unavailable locally |  |
| `--reproduce` | replay the recorded HTTP, browser, or build check locally |  |
| `--env-file <PATH>` | file of local test values |  |
| `--browser-check <UUID>` | exact failed required browser run for the root preview slug |  |
| `--check-fix` | run the original browser spec on the edited repair workspace |  |
| `--workload <APP>` | selected parent app to edit for the browser repair |  |

Uses the recorded GitHub repository, commit and workload directory. --fetch uses local Git HTTPS credentials for private repositories. With --reproduce, exit 0 means the local result matched. On a blocked or mismatched check, use resume_command to check the prepared checkout again.

### preview regression

Find where a recorded PR preview check started failing

`gregale preview regression --failed-deployment <UUID> [--changes] <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--failed-deployment <UUID>` | exact deployment that recorded the failed check | required |
| `--changes` | compare the exact releases at a confirmed boundary |  |

Reads up to 100 previous revisions from stored receipts.

Exit 0 confirms a boundary. Exit 1 includes inconclusive results.

### preview request

Inspect a protected PR preview response

`gregale preview request [--pr <NUMBER>] [--release <UUID>] [--app <SLUG>] [--workload <NAME>] [--method <METHOD>] [--trace] [--head <SHA>] [--path <PATH>] <url-or-path-or-preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--pr <NUMBER>` | select the ready deployment of a pull request |  |
| `--release <UUID>` | select an exact preview deployment (also --deployment) |  |
| `--app <SLUG>` | production parent app (defaults to linked app) |  |
| `--workload <NAME>` | select a recorded workload (defaults to the root) |  |
| `--method <METHOD>` | GET or HEAD (default GET) |  |
| `--trace` | capture request evidence and return an exact diagnostic lookup |  |
| `--head <SHA>` | full pull request head SHA for a verified-path request |  |
| `--path <PATH>` | app-relative route for an exact dashboard link or verified preview slug |  |

Examples:

```sh
gregale preview request RELEASE_URL --path /catalog --trace
gregale preview request https://pr-42-shop-api.gregale.dev/ready --trace
gregale preview request /ready --pr 42 --workload api
gregale preview request /ready --app shop-web --workload api --release <UUID> --method HEAD
```

Pass a Gregale preview URL from any directory. Add --path when using an exact dashboard preview deployment link. To use an app-relative path, pass --pr or --release. For a previously verified route, pass the preview slug, --head, --release, and --path.

### preview trace

Read retained evidence for one protected preview request

`gregale preview trace [--url <URL>] [--app <SLUG>] [--workload-app <SLUG>] [--release <UUID>] <evidence-link|request-id>`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | managed preview URL for a request ID from a live response |  |
| `--app <SLUG>` | production parent app |  |
| `--workload-app <SLUG>` | production workload app from the trace lookup |  |
| `--release <UUID>` | exact preview deployment from the trace lookup (also --deployment) |  |

Examples:

```sh
gregale preview trace 'EVIDENCE_LINK'
gregale --json preview trace REQUEST_ID --url https://pr-42-shop-api.gregale.dev
```

### preview retry

Retry the same PR preview head after configuration repair

`gregale preview retry --head <SHA> <preview-slug>`

| Flag | Meaning | |
|---|---|---|
| `--head <SHA>` | full recorded pull request head SHA | required |

### preview delete

Tear down a preview app

`gregale preview delete <preview-slug>`

Examples:

```sh
gregale preview delete pr-42-my-api
```


## project

Inspect and recover repository projects

`gregale project [<subcommand>] <project-slug>`

### project preview

Set or remove a pull request preview value on every service

#### project preview secret

Set or remove a pull request preview value on every service

`gregale project preview secret <set|unset>`

Values are write-only; previews receive them at their next deploy.

##### project preview secret set

Set KEY=VALUE pairs in every service&#39;s pr-preview scope

`gregale project preview secret set [--from-stdin] <project> [KEY=VALUE...]`

| Flag | Meaning | |
|---|---|---|
| `--from-stdin` | read KEY=VALUE pairs from stdin |  |

##### project preview secret unset

Remove keys from every service&#39;s pr-preview scope

`gregale project preview secret unset <project> <KEY...>`

### project list

List projects in this account

### project get

Show a project and its workloads

`gregale project get <slug>`

### project update

Update repository or production branch

`gregale project update [--repo <OWNER/NAME>] [--branch <BRANCH>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--repo <OWNER/NAME>` | GitHub repository owner/name; empty unbinds |  |
| `--branch <BRANCH>` | production branch |  |

### project delete

Preview or delete a project

`gregale project delete [--dry-run] [--yes] [--detach-services] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview affected state |  |
| `--yes` | confirm project deletion |  |
| `--detach-services` | delete even though its services call each other by name |  |

### project rollback

Roll back a recorded project deploy, callers first

`gregale project rollback [--dry-run] [--yes] [--history] [--targets] [--protect-deploy <UUID>] [--ttl <DURATION>] [--status <OPERATION_ID>] [--preview-resume <OPERATION_ID>] [--resume <OPERATION_ID>] [--pause <OPERATION_ID>] [--preview-undo <OPERATION_ID>] [--undo <OPERATION_ID>] [--all] [--to-deploy <UUID>] [--verify] [--verify-before-cutover] [--stabilize-for <DURATION>] [--verify-live-traffic] [--undo-on-health-failure] [--undo-on-live-traffic-failure] [--acknowledge-releases] [--plan-hash <SHA256>] [--request-id <UUID>] [--timeout <DURATION>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | print the rollback plan |  |
| `--yes` | start the server rollback and wait |  |
| `--history` | list recent project rollbacks and undos |  |
| `--targets` | list recorded deploys eligible for rollback preview |  |
| `--protect-deploy <UUID>` | retain a recorded deploy&#39;s rollback artifacts |  |
| `--ttl <DURATION>` | rollback artifact protection duration (default 168h) |  |
| `--status <OPERATION_ID>` | inspect the server rollback receipt |  |
| `--preview-resume <OPERATION_ID>` | preview the remaining steps of a paused rollback or undo |  |
| `--resume <OPERATION_ID>` | retry a blocked rollback or follow a running one |  |
| `--pause <OPERATION_ID>` | pause a running project rollback or undo |  |
| `--preview-undo <OPERATION_ID>` | preview the exact undo of a paused rollback |  |
| `--undo <OPERATION_ID>` | restore the original revisions from a paused rollback |  |
| `--all` | select each serving service and its current predecessor |  |
| `--to-deploy <UUID>` | restore the revisions recorded for a project deploy |  |
| `--verify` | verify configured HTTP health probes between cutovers |  |
| `--verify-before-cutover` | probe prepared revisions before moving project traffic |  |
| `--stabilize-for <DURATION>` | require healthy post-cutover probes for this duration |  |
| `--verify-live-traffic` | verify configured production 5xx budgets after cutover |  |
| `--undo-on-health-failure` | undo switched services on a confirmed health probe 5xx |  |
| `--undo-on-live-traffic-failure` | undo switched services on a sustained production 5xx breach |  |
| `--acknowledge-releases` | accept rolling back across release commands |  |
| `--plan-hash <SHA256>` | apply the plan printed by --dry-run, --preview-resume, or --preview-undo |  |
| `--request-id <UUID>` | reuse a rollback start request UUID |  |
| `--timeout <DURATION>` | wait per service (default 10m) |  |

By default, select the exact services and predecessors recorded for the latest serving project deploy.

Use --targets to list recent deploy IDs. Pass --to-deploy with --dry-run or --yes to restore the recorded revisions for that deploy.

Use --protect-deploy to retain the artifacts for a known-good deploy. --ttl defaults to 168h and accepts 1s to 168h. The --targets list shows expiry and retained layer bytes.

Dry run reports preflight blockers for every targeted service. The server warms and checks every target before moving traffic. The receipt shows preparation progress and any blockers.

The server continues after the CLI exits. Use --status with the operation ID to inspect progress from any authorized connection.

Run --dry-run and pass its plan hash to --yes --plan-hash with the same options to apply the reviewed plan. If the plan changed, review a fresh preview.

The CLI prints a request ID before submitting a rollback. To retry a start after a lost response, use --yes with the same --request-id and options.

Use --history to find recent rollback and undo receipts. The running operation appears first, followed by the most recent receipts, up to 20 in total.

Use --verify to check configured HTTP health probes after each cutover. A failed check pauses the operation. Fix the service and use --resume to recheck it before continuing.

Use --verify-before-cutover with --verify to probe all configured prepared target revisions at zero traffic before the first cutover. A failed probe or missing verification by the preparation deadline holds traffic.

Use --stabilize-for with --verify to require a 1s to 60s window of healthy probes after each cutover. The next cutover waits for the current service to pass.

Use --verify-live-traffic with --verify to check configured production 5xx budgets on restored services. A budget breach or insufficient evidence by the deadline holds the next cutover.

Use --undo-on-health-failure with --verify to undo switched services after a confirmed health probe 5xx. Use --status with the linked undo ID to follow it.

Use --undo-on-live-traffic-failure with --verify-live-traffic to undo switched services when a sustained production 5xx breach is confirmed again before undo.

Use --pause with a running operation ID to stop further cutovers. Gregale settles committed handoffs and releases unused preparations before reporting the pause.

Use --preview-resume with a paused operation ID to see completed and pending cutovers, blockers, and which verification will run. Pass its hash to --resume --plan-hash to continue the same operation only if the reviewed plan still matches.

Use --undo with a paused rollback ID to restore the original revisions for services that switched. Undo has its own operation ID. Use --status or --resume with that ID to follow it.

Use --preview-undo with a paused rollback ID to see the restored revisions and crossed release runs in reverse cutover order. Pass its plan hash to --undo --plan-hash with the same release acknowledgement to apply the reviewed undo.

Status and undo preview show the artifact hold for each revision that an undo can restore. The hold lasts while the rollback runs and for 24 hours after it pauses. An accepted undo takes over any active holds while it runs.

The receipt shows when HTTP routing committed, when gateways applied it, and when a successful request reached the restored revision.

### project health

Check serving health of every app in a project

`gregale project health <project>`

Same as `app health --project &lt;project&gt;`; takes the same flags.

### project wake

Wake every app in a project before traffic arrives

`gregale project wake <project>`

Same as `app wake --project &lt;project&gt;`; takes the same flags, such as --wait.

### project restart

Restart every app in a project

`gregale project restart <project>`

Same as `app restart --project &lt;project&gt;`; takes the same flags.

### project move

Move a project and its apps to another organization, in a browser

`gregale project move --to-org <ORG> [--from-org <ORG>] <project>`

| Flag | Meaning | |
|---|---|---|
| `--to-org <ORG>` | organization to move into | required |
| `--from-org <ORG>` | organization it is in now (default: your personal account) |  |

Examples:

```sh
gregale project move shop --to-org acme
```

Its apps&#39; crons, domains, alert rules, buckets, queues, managed PostgreSQL databases, secrets and environment variables move with it. The browser page lists them and asks you to confirm. You must be an owner or admin of both organizations.

To undo, move it back.

### project export

Write the project&#39;s services as a plain Compose file

`gregale project export [--format <FORMAT>] [--out <PATH>] <project>`

| Flag | Meaning | |
|---|---|---|
| `--format <FORMAT>` | output format (compose) |  |
| `--out <PATH>` | write to PATH instead of stdout |  |

Examples:

```sh
gregale project export shop --out compose.yaml
```

Env values stay sealed: each variable is referenced by name, as ${NAME}.

Gregale settings are written as x-gregale-* keys; other Compose tools ignore them, and gregale deploy reads them back. Every key: gregale guide compose-keys.

### project import

Import .gregale/project.yaml into the root gregale.yaml project block

`gregale project import [--dry-run] [<dir>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | print the new gregale.yaml without writing |  |

Runs locally; nothing is uploaded.

The existing gregale.yaml is kept as written; the block is appended and checked against the old file before anything changes.


## build

Inspect builds, their provenance and SBOMs

`gregale build [<subcommand>]`

### build status

Show the current status of one build

`gregale build status <id>`

### build list

List builds and discover build IDs

`gregale build list [--app <SLUG>] [--status <STATUS>] [--limit <N>] [--before <CURSOR>] [--cursor <CURSOR>] [--all] [--stream] [--output <PATH>] [--progress <MODE>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | filter to one app |  |
| `--status <STATUS>` | filter by lifecycle status | one of `queued` · `running` · `succeeded` · `failed` · `cancelled` |
| `--limit <N>` | page size (1..200) |  |
| `--before <CURSOR>` | alias for --cursor |  |
| `--cursor <CURSOR>` | opaque cursor from a prior page |  |
| `--all` | walk every page using --limit and --cursor |  |
| `--stream` | emit JSON Lines as pages arrive; stdout requires --json --all |  |
| `--output <PATH>` | publish a new JSON Lines file after all pages complete; requires --all |  |
| `--progress <MODE>` | export progress on stderr; requires --all --output | one of `off` · `plain` · `ndjson` |
| `--timeout <DURATION>` | overall list read budget including page requests and retries (positive duration) |  |

### build provenance

Show the build provenance attestation

`gregale build provenance <id>`

### build sbom

Show the build SBOM

`gregale build sbom <id>`


## github

Connect GitHub and bind apps to repositories

`gregale github [<subcommand>] <slug>`

### github connect

Connect a GitHub account for repo deploys

Examples:

```sh
gregale github connect
```

### github link

Bind an app to a visible GitHub repository

`gregale github link [--installation-id <ID>] --repo <OWNER/NAME> [--branch <BRANCH>] [--deploy-branches <MAPPINGS>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--installation-id <ID>` | GitHub App installation id (the app&#39;s, or the account&#39;s only one, when omitted) |  |
| `--repo <OWNER/NAME>` | GitHub repository OWNER/NAME | required |
| `--branch <BRANCH>` | production branch (defaults to the repository&#39;s default branch) |  |
| `--deploy-branches <MAPPINGS>` | branch=scope mappings |  |

Examples:

```sh
gregale github link my-api --repo acme/my-api --branch main
```

### github status

Show an app&#39;s GitHub connection health

`gregale github status <slug>`

Examples:

```sh
gregale github status my-api
```

### github sync

Reconcile repository access with GitHub

`gregale github sync <slug>`

Examples:

```sh
gregale github sync my-api
```

### github repos

List repositories the connected GitHub installation can see

`gregale github repos [--installation-id <ID>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--installation-id <ID>` | GitHub App installation id (defaults to the app&#39;s, or the account&#39;s only one) |  |

Examples:

```sh
gregale github repos my-api
gregale github repos my-api --installation-id 12345
```

### github setup

Bind GitHub, configure previews, and write an Actions workflow

`gregale github setup [--repo <OWNER/NAME>] [--production-branch <BRANCH>] [--installation-id <ID>] [--deploy-branches <MAPPINGS>] [--pinned-sha <SHA>] [--pin-action] [--enable-action-updates] [--workflow <PATH>] [--preview] [--no-preview] [--browser-checks <SPEC>] [--require-preview-browser-check <SPEC>] [--native-preview-verification] [--verify-preview <PATH>] [--verify-production <PATH>] [--after-production-verified] [--require-github-check <WORKFLOW:JOB>] [--require-deployment-check <WORKFLOW:JOB>] [--require-browser-check <SPEC>] [--preview-action-sha <SHA>] [--preview-ttl-hours <HOURS>] [--preview-bots] [--no-preview-bots] [--preview-drafts] [--no-preview-drafts] [--preview-service-policy <POLICY>] [--root-dir <DIR>] [--ignore <PATHS>] [--rollout <MODE>] [--wait-for <WORKFLOW>] [--dry-run] [--force] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--repo <OWNER/NAME>` | GitHub repository OWNER/NAME (required for a dry run) |  |
| `--production-branch <BRANCH>` | production branch (default: current binding or the repository&#39;s default branch) |  |
| `--installation-id <ID>` | GitHub App installation id (the app&#39;s, or the account&#39;s only one, when omitted) |  |
| `--deploy-branches <MAPPINGS>` | comma-separated branch=environment mappings (default or registered environment) |  |
| `--pinned-sha <SHA>` | pin the generated deploy Action to this full 40-character commit SHA (default: immutable SHA embedded in the CLI release) |  |
| `--pin-action` | resolve the current v0 deploy Action tag to its commit SHA |  |
| `--enable-action-updates` | add a weekly GitHub Actions Dependabot updater |  |
| `--workflow <PATH>` | workflow path relative to repository root |  |
| `--preview` | enable pull-request previews |  |
| `--no-preview` | disable pull-request previews |  |
| `--browser-checks <SPEC>` | run a repository-relative Playwright spec on every private PR deployment |  |
| `--require-preview-browser-check <SPEC>` | prepare an advisory Playwright check for the private PR preview environment, or clear it with an empty value |  |
| `--native-preview-verification` | enable native PR verification from an existing gregale.verify.yaml contract |  |
| `--verify-preview <PATH>` | enable app-mode PR previews and verify this app-relative GET path in GitHub Actions |  |
| `--verify-production <PATH>` | stage production releases at 0% and verify this app-relative GET path |  |
| `--after-production-verified` | run a GitHub Actions smoke job after exact production verification (requires --verify-production) |  |
| `--require-github-check <WORKFLOW:JOB>` | require an exact GitHub Actions workflow job before the staged release takes traffic |  |
| `--require-deployment-check <WORKFLOW:JOB>` | require a GitHub Actions job on the exact staged deployment |  |
| `--require-browser-check <SPEC>` | require a Playwright spec to pass on the staged production release |  |
| `--preview-action-sha <SHA>` | override the preview Action&#39;s immutable source commit pin |  |
| `--preview-ttl-hours <HOURS>` | preview lease in hours (1-720) |  |
| `--preview-bots` | preview pull requests opened by bots such as Dependabot |  |
| `--no-preview-bots` | skip previews for pull requests opened by bots (the default) |  |
| `--preview-drafts` | preview draft pull requests (the default) |  |
| `--no-preview-drafts` | preview a draft pull request only once it is ready for review |  |
| `--preview-service-policy <POLICY>` | preview-to-production service calls: deny\|allow_marked | one of `deny` · `allow_marked` |
| `--root-dir <DIR>` | repository-relative source root for the root workload |  |
| `--ignore <PATHS>` | comma-separated ignored change paths |  |
| `--rollout <MODE>` | production rollout mode: standard\|safe | one of `standard` · `safe` |
| `--wait-for <WORKFLOW>` | deploy a branch push only after this GitHub Actions workflow (its name: field) succeeds for the commit |  |
| `--dry-run` | show generated files without writing or changing remote state |  |
| `--force` | overwrite an existing workflow file |  |

Examples:

```sh
gregale github setup my-api --repo acme/my-api --dry-run
gregale github setup my-api --repo acme/my-api --verify-preview /healthz
gregale github setup my-api --repo acme/my-api --native-preview-verification
gregale github setup my-api --repo acme/my-api --wait-for CI
```

### github disconnect

Remove the app&#39;s GitHub repository binding

`gregale github disconnect [--yes] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm removing the repository binding |  |


## registry

Manage registry credentials, signing keys and published images

`gregale registry [<subcommand>]`

### registry deploy

Deploy an image after CI publishes its immutable digest

`gregale registry deploy --app <slug> --image <REF> [--scope <SLUG>] [--env <SLUG>] [--wait] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--image <REF>` | published digest-pinned image reference | required |
| `--scope <SLUG>` | deployment scope |  |
| `--env <SLUG>` | registered project environment (also --environment) |  |
| `--wait` | wait for the image deployment |  |
| `--timeout <DURATION>` | deployment wait timeout |  |

### registry list

List registry credentials

`gregale registry list [--app <slug>] [--project <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (or --project) |  |
| `--project <slug>` | project slug: credentials every app of the project pulls with when it holds none for the host |  |

### registry set

Set a registry credential on an app or a project

`gregale registry set [--app <slug>] [--project <slug>] --registry <host> [--user <user>] [--password-stdin] [--docker-config <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (or --project) |  |
| `--project <slug>` | project slug: credentials every app of the project pulls with when it holds none for the host |  |
| `--registry <host>` | registry host | required |
| `--user <user>` | registry username (required unless --docker-config) |  |
| `--password-stdin` | read the registry password/token from stdin |  |
| `--docker-config <PATH>` | copy the credential `docker login` stored for --registry from this config.json or its directory, including credential helpers |  |

A project credential serves every app of the project, including the apps its next deploy creates, for the hosts an app holds no credential of its own for.

### registry delete

Remove a registry credential

`gregale registry delete [--app <slug>] [--project <slug>] --registry <host>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (or --project) |  |
| `--project <slug>` | project slug |  |
| `--registry <host>` | registry host | required |


## test

Run scenario suites, lifecycle checks, load tests and chaos

`gregale test [<subcommand>] [--scenario <NAME>] [--suite <NAME>] [--fail-fast] [--validate] [--preflight] [--engine <ENGINE>] [--base-url <URL>] [--data <PATH>] [--load] [--vus <N>] [--rate <N>] [--iterations <N>] [--duration <DURATION>] [--pacing <DURATION>] [--progress] [--baseline <PATH>] [--sweep-baseline <PATH>] [--recovery-baseline <PATH>] [--profile <PROFILE>] [--repeat <N>] [--max-workload-minutes <N>] [--manifest <PATH>] [--report <PATH>] [--junit <PATH>] [--html <PATH>] [--verbose]`

| Flag | Meaning | |
|---|---|---|
| `--scenario <NAME>` | scenario declared in gregale-test.yaml |  |
| `--suite <NAME>` | named suite; run members sequentially in declaration order |  |
| `--fail-fast` | stop after the first failed run and cleanup; report remaining runs as skipped |  |
| `--validate` | validate local scenario sources without a platform login |  |
| `--preflight` | check account entitlements and developer app capacity |  |
| `--engine <ENGINE>` | execution engine (default real-vm) | one of `real-vm` · `local` · `simulated` |
| `--base-url <URL>` | loopback origin or https://&lt;app&gt;.gregale.dev (optional with local.command) |  |
| `--data <PATH>` | JSON or CSV case data, one run per row (real-vm rows share one deploy per profile) |  |
| `--load` | repeat native HTTP journeys concurrently with the local engine |  |
| `--vus <N>` | concurrent users or arrival-rate concurrency cap (1..50, default 1) |  |
| `--rate <N>` | target journeys per second with --load and duration (1..1000) |  |
| `--iterations <N>` | total journeys for --load (1..10000, default 100) |  |
| `--duration <DURATION>` | schedule journeys for this duration with --load (1s..5m) |  |
| `--pacing <DURATION>` | pause between each user&#39;s load journeys (0s..1m) |  |
| `--progress` | print live load progress to stderr |  |
| `--baseline <PATH>` | compare local load with a saved successful JSON report; apply regression budgets |  |
| `--sweep-baseline <PATH>` | compare resilience sweeps with a saved JSON report |  |
| `--recovery-baseline <PATH>` | compare resilience recovery with a saved successful JSON report |  |
| `--profile <PROFILE>` | required lifecycle (default all) | one of `warm` · `cold` · `restored` · `all` |
| `--repeat <N>` | runs per lifecycle profile or local case (1..20) |  |
| `--max-workload-minutes <N>` | abort if the estimated VM workload-minute ceiling exceeds N |  |
| `--manifest <PATH>` | scenario manifest path |  |
| `--report <PATH>` | write a JSON report |  |
| `--junit <PATH>` | write a JUnit XML report |  |
| `--html <PATH>` | write a standalone HTML report |  |
| `--verbose` | stream each test workload&#39;s full deploy output |  |

Examples:

```sh
gregale test init --from openapi.yaml --project my-api
gregale test import --from collection.json --project my-api
gregale test --validate
gregale test --suite smoke --engine local --fail-fast --junit test-results.xml
gregale test --suite smoke --engine local --report test-results.json --junit test-results.xml --html test-results.html
gregale test compare baseline.json current.json --budget test-budget.yaml --html comparison.html
gregale test --suite regression --validate
gregale test --scenario customer-export --preflight
gregale test --scenario customer-export --profile restored --repeat 3 --max-workload-minutes 135 --report test-results.json --junit test-results.xml
gregale test --scenario api-smoke --engine local
gregale test --scenario api-smoke --engine local --load --baseline baseline.json --report current.json --junit current.xml
gregale test --scenario customer-export --engine local --base-url http://localhost:3000 --data cases.json
gregale test --scenario api-smoke --engine local --base-url http://localhost:3000 --load --vus 5 --duration 30s --pacing 100ms --progress
gregale test --scenario api-smoke --engine local --load --rate 20 --duration 30s --vus 10 --progress
gregale test --scenario customer-export --engine simulated
```

### test chaos

Run one scenario profile with a scoped service fault

`gregale test chaos --scenario <NAME> [--manifest <PATH>] --target <SERVICE> [--from <SERVICE>] [--latency <DURATION>] [--error <CODE>] [--tcp-port <PORT>] [--direction <DIRECTION>] [--bandwidth <N>] [--timeout] [--reset] [--reset-after <DURATION>] [--connect-timeout] [--connect-refused] [--dns-latency <DURATION>] [--dns-timeout] [--dns-servfail] [--dns-nxdomain] [--percent <N>] [--duration <DURATION>] [--profile <PROFILE>] [--seed <N>] [--validate]`

| Flag | Meaning | |
|---|---|---|
| `--scenario <NAME>` | scenario declared in gregale-test.yaml | required |
| `--manifest <PATH>` | scenario manifest path |  |
| `--target <SERVICE>` | scenario service workload to affect | required |
| `--from <SERVICE>` | only affect calls from this workload |  |
| `--latency <DURATION>` | add this delay to selected requests, such as 1500ms |  |
| `--error <CODE>` | return this synthetic HTTP 5xx status |  |
| `--tcp-port <PORT>` | target TCP port; selects TCP latency |  |
| `--direction <DIRECTION>` | TCP traffic direction | one of `upstream` · `downstream` · `both` |
| `--bandwidth <N>` | TCP throughput cap in KiB/s |  |
| `--timeout` | stall TCP traffic until the lease expires |  |
| `--reset` | reset selected TCP connections |  |
| `--reset-after <DURATION>` | delay before a TCP reset |  |
| `--connect-timeout` | hold new service connections until timeout or fault clear |  |
| `--connect-refused` | reset new service connections before reaching the target |  |
| `--dns-latency <DURATION>` | delay private service-name DNS responses |  |
| `--dns-timeout` | drop private service-name DNS queries |  |
| `--dns-servfail` | return SERVFAIL for private service-name DNS queries |  |
| `--dns-nxdomain` | return NXDOMAIN for private service-name DNS queries |  |
| `--percent <N>` | fraction of matching requests, DNS queries, or TCP connections affected (1..100) |  |
| `--duration <DURATION>` | maximum fault lease duration (1s..5m) |  |
| `--profile <PROFILE>` | real-VM lifecycle profile | one of `warm` · `cold` · `restored` |
| `--seed <N>` | deterministic fault-selection seed |  |
| `--validate` | check the manifest and chaos plan without deploying |  |

Examples:

```sh
gregale test chaos --scenario cache-resilience --target cache --tcp-port 6379 --bandwidth 64 --direction downstream
gregale test chaos --scenario customer-export --target inventory --error 503 --percent 10 --duration 5m
gregale test chaos --scenario customer-export --target payment --latency 1500ms --percent 20 --from worker --profile restored
gregale test chaos --scenario customer-export --target inventory --dns-nxdomain --percent 100
gregale test chaos --scenario cache-resilience --target cache --tcp-port 6379 --connect-timeout --duration 8s
gregale test chaos --scenario cache-resilience --target cache --tcp-port 6379 --connect-refused
```

### test coverage

Render offline campaign coverage trends from ordered reports

#### test coverage report

Render offline campaign coverage trends from ordered reports

`gregale test coverage report [--manifest <PATH>] --scenario <NAME> --config <PATH> --html <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--manifest <PATH>` | campaign scenario manifest |  |
| `--scenario <NAME>` | campaign scenario name | required |
| `--config <PATH>` | ordered report inputs and tolerances YAML | required |
| `--html <PATH>` | standalone HTML trend output | required |

### test recovery

Render recovery performance trends from campaign reports

#### test recovery report

Render recovery performance trends from campaign reports

`gregale test recovery report [--manifest <PATH>] --scenario <NAME> --config <PATH> --html <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--manifest <PATH>` | campaign scenario manifest |  |
| `--scenario <NAME>` | campaign scenario name | required |
| `--config <PATH>` | ordered reports and recovery tolerances YAML | required |
| `--html <PATH>` | standalone HTML recovery trend output | required |

Works offline on ordered reports.

### test rehearse

Compare two pinned Git revisions with one trusted behavior scenario

`gregale test rehearse [--repo <DIR>] --base <REF> --candidate <REF> [--manifest <PATH>] --scenario <NAME> [--engine <ENGINE>] [--profile <PROFILE>] [--repeat <N>] [--max-workload-minutes <N>] [--efficiency] [--efficiency-idle-gap <DURATION>] [--efficiency-compute-budget <PERCENT>] [--validate] [--report <PATH>] [--html <PATH>] [--markdown <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--repo <DIR>` | local Git checkout containing both revisions and trusted inputs |  |
| `--base <REF>` | baseline revision resolved once to a commit | required |
| `--candidate <REF>` | candidate revision resolved once to a commit | required |
| `--manifest <PATH>` | trusted manifest from the invoking checkout |  |
| `--scenario <NAME>` | scenario with declared behavior observations | required |
| `--engine <ENGINE>` | execution engine (default real-vm) | one of `real-vm` · `local` · `simulated` |
| `--profile <PROFILE>` | real-vm lifecycle profile (default warm) | one of `warm` · `cold` · `restored` · `all` |
| `--repeat <N>` | fresh runs per revision and profile (1..20; default 1) |  |
| `--max-workload-minutes <N>` | required total real-vm workload-minute limit across both revisions |  |
| `--efficiency` | measure steady and burst HTTP efficiency on both pinned revisions |  |
| `--efficiency-idle-gap <DURATION>` | idle time between the two bursts (default 75s) |  |
| `--efficiency-compute-budget <PERCENT>` | advisory compute increase budget with same-build calibration (requires at least 3 repeats) |  |
| `--validate` | validate both snapshots without execution or platform access |  |
| `--report <PATH>` | required combined JSON receipt for execution; new file |  |
| `--html <PATH>` | standalone comparison HTML; new file |  |
| `--markdown <PATH>` | comparison Markdown; new file |  |

Examples:

```sh
gregale test rehearse --base main --candidate HEAD --scenario customer-export --engine simulated --report rehearsal.json --html rehearsal.html
gregale test rehearse --base main --candidate HEAD --scenario customer-export --profile restored --max-workload-minutes 90 --report rehearsal.json
```

### test init

Create public GET smoke checks from a local OpenAPI document

`gregale test init --from <PATH> --project <SLUG> [--source <DIR>] [--scenario <NAME>] [--output <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--from <PATH>` | local OpenAPI 3.0 or 3.1 document | required |
| `--project <SLUG>` | Gregale project slug | required |
| `--source <DIR>` | application source directory, relative to the manifest (default: the workload holding --from; at a Compose root, the one service publishing ports; else .) |  |
| `--scenario <NAME>` | scenario name |  |
| `--output <PATH>` | new manifest path |  |

Examples:

```sh
gregale test init --from openapi.yaml --project my-api --source .
```

### test replay

Replay a failure, configuration or sweep run from a saved report

`gregale test replay --from <PATH> --run-id <ID> [--manifest <PATH>] [--validate] [--report <PATH>] [--junit <PATH>] [--html <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--from <PATH>` | saved JSON report containing the failed run | required |
| `--run-id <ID>` | replayable isolated run ID | required |
| `--manifest <PATH>` | original scenario manifest |  |
| `--validate` | validate replay without provisioning |  |
| `--report <PATH>` | write replay JSON report |  |
| `--junit <PATH>` | write replay JUnit report |  |
| `--html <PATH>` | write replay HTML report |  |

Examples:

```sh
gregale test replay --from failed.json --run-id RUN_ID --manifest gregale-test.yaml --validate
gregale test replay --from failed.json --run-id RUN_ID --manifest gregale-test.yaml --report replay.json
```

Covers real-VM failures and passing recovery or duration configurations.

### test minimize

Minimize faults, outages, stability checks or recovery deadlines

`gregale test minimize --from <PATH> --run-id <ID> --assertion <TARGET> [--mode <MODE>] [--rule-index <N>] [--resolution <DURATION>] [--max-rate-kib-per-second <N>] [--rate-resolution-kib-per-second <N>] [--percent-resolution <N>] [--max-recovery-within <DURATION>] [--duration-resolution <DURATION>] [--stability-resolution <DURATION>] [--recovery-resolution <DURATION>] [--manifest <PATH>] [--max-runs <N>] --max-workload-minutes <N> [--validate] [--report <PATH>] [--junit <PATH>] [--html <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--from <PATH>` | saved JSON report containing the original failure | required |
| `--run-id <ID>` | original replayable isolated run ID | required |
| `--assertion <TARGET>` | recovery assertion: STEP/PHASE or STEP/PHASE/REQUEST | required |
| `--mode <MODE>` | minimize rules (default), latency, bandwidth, percent, recovery, stability, or duration | one of `rules` · `latency` · `bandwidth` · `percent` · `recovery` · `stability` · `duration` |
| `--rule-index <N>` | required original zero-based rule index in severity modes |  |
| `--resolution <DURATION>` | latency search resolution (default 25ms; whole milliseconds) |  |
| `--max-rate-kib-per-second <N>` | required bandwidth search ceiling (1..1000000 KiB/s) |  |
| `--rate-resolution-kib-per-second <N>` | bandwidth search resolution (default 1 KiB/s) |  |
| `--percent-resolution <N>` | percentage search resolution (default 1; 1..100 percentage points) |  |
| `--max-recovery-within <DURATION>` | required recovery deadline ceiling fitting the existing phase |  |
| `--duration-resolution <DURATION>` | fault duration search resolution (default 100ms; whole milliseconds) |  |
| `--stability-resolution <DURATION>` | stability observation search resolution (default 25ms; whole milliseconds) |  |
| `--recovery-resolution <DURATION>` | recovery deadline search resolution (default 25ms; whole milliseconds) |  |
| `--manifest <PATH>` | original scenario manifest |  |
| `--max-runs <N>` | maximum fresh runs including confirmations (2..20; default 10) |  |
| `--max-workload-minutes <N>` | required maximum estimated VM workload-minutes | required |
| `--validate` | validate selection and budgets without provisioning |  |
| `--report <PATH>` | required JSON output for execution |  |
| `--junit <PATH>` | write minimization JUnit report |  |
| `--html <PATH>` | write minimization HTML report |  |

Examples:

```sh
gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --mode duration --duration-resolution 100ms --max-runs 20 --max-workload-minutes 180 --report duration.json
gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --max-runs 10 --max-workload-minutes 180 --validate
gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery/checkout --max-runs 10 --max-workload-minutes 180 --report minimized.json --html minimized.html
gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --mode stability --stability-resolution 100ms --max-runs 20 --max-workload-minutes 180 --report stability.json
gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --mode recovery --max-recovery-within 10s --recovery-resolution 100ms --max-runs 20 --max-workload-minutes 180 --report deadline.json
```

### test compare

Compare saved JSON run reports, enforce budgets, and write summaries

`gregale test compare [--budget <PATH>] [--html <PATH>] [--markdown <PATH>] [--github-summary] <before.json> <after.json>`

| Flag | Meaning | |
|---|---|---|
| `--budget <PATH>` | apply comparison budgets from a YAML file; fail if a check fails or is inconclusive |  |
| `--html <PATH>` | write a standalone HTML comparison report |  |
| `--markdown <PATH>` | write a Markdown comparison summary |  |
| `--github-summary` | append a Markdown summary to GITHUB_STEP_SUMMARY |  |

Examples:

```sh
gregale test compare baseline.json current.json
gregale test compare baseline.json current.json --budget test-budget.yaml --markdown comparison.md
gregale test compare baseline.json current.json --budget test-budget.yaml --github-summary
```

### test ci

Set up GitHub Actions for scenario tests

#### test ci init

Generate GitHub Actions for scenario tests

`gregale test ci init [--manifest <PATH>] [--suite <NAME>] [--engine <ENGINE>] [--load] [--repeat <N>] [--profiles <LIST>] [--max-workload-minutes <N>] [--env <NAME>] [--branch <NAME>] [--baseline-max-age-days <N>] [--workflow <PATH>] [--budget <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--manifest <PATH>` | scenario manifest path |  |
| `--suite <NAME>` | suite from the manifest (inferred when exactly one exists) |  |
| `--engine <ENGINE>` | override suite engine for CI | one of `local` · `simulated` · `real-vm` |
| `--load` | include local HTTP load execution |  |
| `--repeat <N>` | runs per scenario (default 1; default 3 with --load) |  |
| `--profiles <LIST>` | real-VM lifecycle profiles (all or comma-separated) |  |
| `--max-workload-minutes <N>` | required real-VM workload-minute limit per profile job |  |
| `--env <NAME>` | GitHub environment containing real-VM credentials (also --environment) |  |
| `--branch <NAME>` | baseline branch for local and simulated workflows |  |
| `--baseline-max-age-days <N>` | maximum baseline artifact age (default 30; 0 disables age check) |  |
| `--workflow <PATH>` | new GitHub Actions workflow path |  |
| `--budget <PATH>` | comparison budget path for local and simulated workflows |  |

Examples:

```sh
gregale test ci init --manifest gregale-test.yaml --suite smoke
gregale test ci init --manifest gregale-test.yaml --suite smoke --baseline-max-age-days 14
gregale test ci init --manifest tests/scenario-acceptance/gregale-test.yaml --suite real-vm --engine real-vm --profiles warm,cold,restored --max-workload-minutes 135
```

Supports local, simulated and real-VM tests.

### test import

Create draft requests from a Postman Collection v2.1 export

`gregale test import --from <PATH> --project <SLUG> [--source <DIR>] [--scenario <NAME>] [--output <PATH>] [--requests-only] [--skip-unsupported] [--status <CODE>]`

| Flag | Meaning | |
|---|---|---|
| `--from <PATH>` | local Postman Collection v2.1 JSON export | required |
| `--project <SLUG>` | Gregale project slug | required |
| `--source <DIR>` | command working directory |  |
| `--scenario <NAME>` | scenario name (default api-collection) |  |
| `--output <PATH>` | new manifest path |  |
| `--requests-only` | explicitly omit Postman scripts; add their assertions and setup as native steps |  |
| `--skip-unsupported` | leave out requests that cannot be converted and list them |  |
| `--status <CODE>` | fallback expected status without a unique saved response (default 200) |  |

Examples:

```sh
gregale test import --from collection.json --project my-api
gregale test import --from collection.json --project my-api --requests-only --status 202
```


## app

Inspect, change, scale and operate apps

`gregale app [<subcommand>]`

### app list

List your apps

`gregale app list [--selector|-l <SELECTOR>] [--dry-run] [--quiet|-q] [--yes]`

| Flag | Meaning | |
|---|---|---|
| `--selector|-l <SELECTOR>` | only apps whose labels match (preview) |  |
| `--dry-run` | preview app deletion without changing resources |  |
| `--quiet|-q` | delete one app without prompting |  |
| `--yes` | confirm app deletion without prompting |  |

Examples:

```sh
gregale app list
gregale app list --json
gregale app list -l team=billing
gregale app delete my-api --dry-run
gregale app delete my-api --yes
```

### app delete

Delete an app; restore it within the deletion grace window

`gregale app delete [--dry-run] [--yes] [--quiet] [-q] [--delete-bindings] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview deletion without changing resources |  |
| `--yes` | confirm deletion without prompting; required in non-interactive and JSON mode |  |
| `--quiet` | confirm deletion without prompting (alias of --yes) |  |
| `-q` | confirm deletion without prompting (alias of --yes) |  |
| `--delete-bindings` | revoke the app&#39;s managed PostgreSQL bindings first (deleting the app otherwise refuses while any is live) |  |

Also accepted as delete.

### app restore

Restore an app during its deletion grace window

`gregale app restore <slug>`

### app purge

Permanently remove a deleted app now and free its name

`gregale app purge [--yes] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | purge without prompting; required in non-interactive and JSON mode |  |

Examples:

```sh
gregale app delete api --yes && gregale app purge api --yes
```

A deleted app keeps its name for seven days so it can be restored; purge ends that window at once, so a redeploy (for example the same Compose file under a new project) can reuse the name.

Purging cannot be undone. Delete the app&#39;s object storage buckets first.

### app move

Move an app outside any project to another organization, in a browser

`gregale app move --to-org <ORG> [--from-org <ORG>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--to-org <ORG>` | organization to move into | required |
| `--from-org <ORG>` | organization it is in now (default: the app&#39;s own) |  |

Examples:

```sh
gregale app move api --to-org acme
```

The browser page lists what moves with it and asks you to confirm. You must be an owner or admin of both organizations.

To undo, move it back.

### app instances

Show an app&#39;s live instances and their state

`gregale app instances [--all] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--all` | include the newest 100 retained history rows (parked rows expire after 30d by default) |  |

### app park

Stop all of an app&#39;s instances until its next request

`gregale app park <slug>`

Examples:

```sh
gregale app park my-api
```

A min-instances floor stays off, and unbilled, until the next request.

### app wake

Wake a parked app before traffic arrives

`gregale app wake [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | wait for the requested wake to reach running |  |
| `--timeout <DURATION>` | maximum time to wait for the requested wake (default 1m) |  |
| `--poll-interval <DURATION>` | interval between instance status checks (default 250ms) |  |

Examples:

```sh
gregale app wake my-api
gregale app wake --wait --timeout 2m my-api
```

### app wake-ahead

Wake the services an app calls while the app itself wakes

`gregale app wake-ahead <slug> [on|off]`

Examples:

```sh
gregale app wake-ahead my-api
gregale app wake-ahead my-api on
gregale app wake-ahead my-api off --json
```

### app wake-timeline

Show the step-by-step timeline of one app wake

`gregale app wake-timeline [--app <SLUG>] [--since <RFC3339>] [--limit <N>] [--all] [--verbose] [<slug>] <wake-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (alternative to the leading slug positional) |  |
| `--since <RFC3339>` | RFC3339 timestamp |  |
| `--limit <N>` | page size (1..1000) |  |
| `--all` | walk every page |  |
| `--verbose` | show detailed restore phases in human output |  |

### app binding

Inspect an app&#39;s resource bindings and credential rotation

`gregale app binding [call|probe-policy|verification|release-policy|service|check|object-storage|verify] [--release <ID|vN>] [--require-complete] [--env <SCOPE>] <app>`

| Flag | Meaning | |
|---|---|---|
| `--release <ID|vN>` | inspect exact deployment service bindings, including frozen environment routes (also --deployment) |  |
| `--require-complete` | fail if binding metadata, verification, runtime freshness or refresh progress is incomplete |  |
| `--env <SCOPE>` | filter resource bindings by environment scope; app-wide bindings remain included (also --scope) |  |

#### app binding call

Invoke a path on one live deployment over the private binding

`gregale app binding call [--target-deployment <ID>] [--release <ID>] [--caller-deployment <ID|vN>] --path <PATH> [--expect-status <CODE>] [--poll-interval <D>] [--wait-timeout <D>] <app> <service>`

| Flag | Meaning | |
|---|---|---|
| `--target-deployment <ID>` | exact live target deployment UUID to invoke (or use --deployment) |  |
| `--release <ID>` | alias for --target-deployment (also --deployment) |  |
| `--caller-deployment <ID|vN>` | exact live caller deployment, including zero-traffic candidates |  |
| `--path <PATH>` | absolute path on the target service | required |
| `--expect-status <CODE>` | require this exact HTTP status; default accepts any 2xx response |  |
| `--poll-interval <D>` | status polling interval while the smoke task runs |  |
| `--wait-timeout <D>` | maximum time to wait for the smoke task |  |

Examples:

```sh
gregale app binding call public-api billing --caller-deployment v12 --target-deployment TARGET_UUID --path /ready --expect-status 200
```

#### app binding probe-policy

Configure or remove an outbound integration probe

`gregale app binding probe-policy <set>`

##### app binding probe-policy set

Configure or remove an outbound integration probe

`gregale app binding probe-policy set [--path <PATH>] [--method <METHOD>] [--expect-status <STATUS>] [--delete] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--path <PATH>` | provider path declared safe to probe |  |
| `--method <METHOD>` | GET or HEAD (default GET) |  |
| `--expect-status <STATUS>` | expected successful response status (default 200) |  |
| `--delete` | remove probe configuration |  |

Examples:

```sh
gregale app binding probe-policy set INTEGRATION_ID --path /health --method GET --expect-status 200
```

#### app binding verification

Inspect, resume or cancel a durable binding verification run

`gregale app binding verification <list|diagnostics|status|resume|cancel>`

##### app binding verification list

List retained receipt summaries without requalifying evidence

`gregale app binding verification list [--limit <N>] [--cursor <CURSOR>] [--release <UUID>] [--status <STATUS>] [--scope <SCOPE>] [--include-members] <app>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size (default 20; range 1–100) |  |
| `--cursor <CURSOR>` | next page cursor; reuse filters |  |
| `--release <UUID>` | exact deployment filter (also --deployment) |  |
| `--status <STATUS>` | stored state or observed expiry |  |
| `--scope <SCOPE>` | deployment scope |  |
| `--include-members` | include graph members with root linkage |  |

##### app binding verification diagnostics

Explain blockers, public changes and recovery actions

`gregale app binding verification diagnostics <app> <run-id>`

##### app binding verification status

Read the original plan and current resource progress

`gregale app binding verification status <app> <run-id>`

##### app binding verification resume

Continue the original review without renewing deadlines

`gregale app binding verification resume [--progress <MODE>] [--status-read-retries <N>] [--concurrency <N>] [--poll-interval <DURATION>] [--wait-timeout <DURATION>] <app> <run-id>`

| Flag | Meaning | |
|---|---|---|
| `--progress <MODE>` | durable stderr progress: auto, plain, ndjson or off |  |
| `--status-read-retries <N>` | transient durable status GET retries (default 3; range 0–8) |  |
| `--concurrency <N>` | concurrent probe limit (default 2; range 1–8) |  |
| `--poll-interval <DURATION>` | probe polling interval |  |
| `--wait-timeout <DURATION>` | wait budget bounded by the original deadline |  |

##### app binding verification cancel

Block new admission and cancel unfinished owned work

`gregale app binding verification cancel <app> <run-id>`

#### app binding release-policy

Require fresh binding evidence for traffic increases in a scope

`gregale app binding release-policy <get|set>`

##### app binding release-policy get

Read the stored release policy

`gregale app binding release-policy get [--scope <SCOPE>] <app>`

| Flag | Meaning | |
|---|---|---|
| `--scope <SCOPE>` | deployment scope (default default) |  |

##### app binding release-policy set

Replace the release policy using its current revision

`gregale app binding release-policy set [--scope <SCOPE>] [--mode <off|enforce>] [--require-verification] [--max-age <DURATION>] [--require-application-ack] [--object-storage-require <PREFIX=read|write|read_write>] [--object-storage-probe <PREFIX=FILE>] [--environment-object-storage-probe <PREFIX=FILE>] [--clear-object-storage-requirements] [--queue-require <NAME=consumer_readiness>] [--clear-queue-requirements] --expected-revision <N> [--reason <TEXT>] <app>`

| Flag | Meaning | |
|---|---|---|
| `--scope <SCOPE>` | deployment scope (default default) |  |
| `--mode <off|enforce>` | disable or enable enforcement |  |
| `--require-verification` | alias for --mode enforce |  |
| `--max-age <DURATION>` | maximum verification age (default 10m; 1s to 24h) |  |
| `--require-application-ack` | require current application acknowledgements |  |
| `--object-storage-require <PREFIX=read|write|read_write>` | require storage operations (repeatable; replaces all storage requirements) |  |
| `--object-storage-probe <PREFIX=FILE>` | require the exact restored object from a checked probe file (repeatable) |  |
| `--environment-object-storage-probe <PREFIX=FILE>` | approve a checked restore probe for managed environment qualification (repeatable) |  |
| `--clear-object-storage-requirements` | explicitly remove all storage operation requirements |  |
| `--queue-require <NAME=consumer_readiness>` | require push queue readiness (repeatable; connectivity remains partial) |  |
| `--clear-queue-requirements` | explicitly remove all queue readiness requirements |  |
| `--expected-revision <N>` | current policy revision; use 0 initially | required |
| `--reason <TEXT>` | update reason; required when disabling enforcement |  |

Examples:

```sh
gregale app binding release-policy set public-api --scope production --require-verification --max-age 10m --expected-revision 0
```

#### app binding service

Configure standalone service bindings

`gregale app binding service <explain|export|check|configure|apply>`

##### app binding service explain

Explain service authorization, optionally for one deployment

`gregale app binding service explain [--release <ID>] [--env <ENV>] [--method <METHOD>] [--path <PATH>] <caller> <target>`

| Flag | Meaning | |
|---|---|---|
| `--release <ID>` | exact caller deployment UUID; use server routing and effective policy (also --deployment) |  |
| `--env <ENV>` | assert deployment environment; requires --deployment (also --scope) |  |
| `--method <METHOD>` | HTTP method (default GET) |  |
| `--path <PATH>` | origin-form request path (default /) |  |

Exits 0 when allowed, 1 when denied, and 2 when indeterminate or on error.

##### app binding service export

Export live service settings as a reusable policy

`gregale app binding service export [--out <PATH>] <app>`

| Flag | Meaning | |
|---|---|---|
| `--out <PATH>` | write to a new private file (default stdout) |  |

##### app binding service check

Compare live settings with a policy; exits 0 match, 1 drift, 2 error

`gregale app binding service check --file <PATH> <app>`

| Flag | Meaning | |
|---|---|---|
| `--file <PATH>` | JSON service binding settings policy | required |

##### app binding service configure

Patch service targets, permissions, reliability and URL transport

`gregale app binding service configure [--plan-out <PATH>] --file <PATH> [--dry-run] <app>`

| Flag | Meaning | |
|---|---|---|
| `--plan-out <PATH>` | save a reviewed plan without changes; destination must be new |  |
| `--file <PATH>` | JSON service binding settings patch | required |
| `--dry-run` | show current and proposed binding settings without changes |  |

Examples:

```sh
gregale app binding service configure public-api --file policy.json --dry-run
```

##### app binding service apply

Apply a saved service binding plan if reviewed settings are unchanged

`gregale app binding service apply --plan <PATH> <app>`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | saved service binding plan | required |

#### app binding check

Evaluate recorded binding evidence and runtime freshness for CI

`gregale app binding check [--interactive] [--app <SLUG>] [--scope <SCOPE>] [--max-verification-age <DURATION>] [--release <ID|vN>] [--allow-unsupported] [--require-application-ack] [--release-policy] [--object-storage-require <PREFIX=read|write|read_write>] [--queue-require <NAME=consumer_readiness>] [--require-bindings] [--ignore-manifest] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a live deployment and readiness options |  |
| `--app <SLUG>` | app slug (linked app or picker in interactive mode) |  |
| `--scope <SCOPE>` | require the selected deployment to use this scope (default its current scope) |  |
| `--max-verification-age <DURATION>` | maximum age of passed probe evidence (default 10m) |  |
| `--release <ID|vN>` | exact live deployment whose evidence must pass, including zero-traffic candidates (also --deployment) |  |
| `--allow-unsupported` | waive connectivity coverage for active queue and outbound bindings |  |
| `--require-application-ack` | require current PostgreSQL/object-storage application acknowledgements |  |
| `--release-policy` | apply stored scope requirements and confirm the policy after every inventory evaluation (read-only) |  |
| `--object-storage-require <PREFIX=read|write|read_write>` | require recorded storage operation evidence (repeatable; no writes) |  |
| `--queue-require <NAME=consumer_readiness>` | require recorded push queue readiness (repeatable; connectivity remains partial) |  |
| `--require-bindings` | fail when no active binding is in scope (default: warn and pass) |  |
| `--ignore-manifest` | do not require the databases ./gregale.yaml declares for the app |  |
| `--wait` | poll read-only inventory while probes, refreshes or application acknowledgements are pending |  |
| `--timeout <DURATION>` | maximum waiting or policy-aware preflight time (default 5m) |  |
| `--poll-interval <DURATION>` | inventory polling interval with --wait (default 1s) |  |

Examples:

```sh
gregale app binding check --app my-api --interactive
gregale app binding check my-api --max-verification-age 10m --json
gregale app binding check my-api --scope production
gregale app binding check my-api --release v12 --release-policy --wait --json
gregale app binding check my-api --release v12 --max-verification-age 10m --json
```

#### app binding object-storage

Manage app-to-bucket compute bindings

`gregale app binding object-storage <list|rotate|revoke>`

##### app binding object-storage list

List safe binding metadata

`gregale app binding object-storage list <app> <bucket>`

Examples:

```sh
gregale app binding object-storage list my-api assets
```

##### app binding object-storage rotate

Rotate a binding credential and optionally wait for retirement

`gregale app binding object-storage rotate [--wait] [--wait-timeout <DURATION>] [--poll-interval <DURATION>] <app> <bucket> <binding-id>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | wait for the previous credential to retire |  |
| `--wait-timeout <DURATION>` | maximum time to wait for rotation (default 5m) |  |
| `--poll-interval <DURATION>` | status polling interval while waiting (default 1s) |  |

Examples:

```sh
gregale app binding object-storage rotate my-api assets BINDING_ID --wait
```

##### app binding object-storage revoke

Revoke a binding credential

`gregale app binding object-storage revoke <app> <bucket> <binding-id>`

Examples:

```sh
gregale app binding object-storage revoke my-api assets BINDING_ID
```

#### app binding verify

Check a private route or test a PostgreSQL or storage binding

`gregale app binding verify [--all] [--require-complete] [--release-policy] [--durable] [--run-id <UUID>] [--progress <MODE>] [--status-read-retries <N>] [--concurrency <N>] [--dry-run] [--postgres <ENVIRONMENT_KEY>] [--outbound <INTEGRATION_ID>] [--object-storage <PREFIX>] [--probe-file <FILE>] [--object-key <KEY>] [--expected-sha256 <BASE64>] [--expected-bucket <BUCKET>] [--expected-endpoint <URL>] [--expected-region <REGION>] [--queue <BINDING>] [--queue-publish] [--object-storage-write] [--object-storage-probe <PREFIX=FILE>] [--release <ID|vN>] [--poll-interval <D>] [--wait-timeout <D>] <app> [<service>]`

| Flag | Meaning | |
|---|---|---|
| `--all` | verify services, PostgreSQL, storage, outbound and eligible queues (publication opt-in) |  |
| `--require-complete` | with --all, fail unless every eligible binding is checked and passes |  |
| `--release-policy` | reuse current evidence, verify required bindings and wait for policy-aware preflight |  |
| `--durable` | persist a single-app release-policy verification receipt |  |
| `--run-id <UUID>` | caller-selected durable run identity for recovery |  |
| `--progress <MODE>` | durable stderr progress: auto, plain, ndjson or off |  |
| `--status-read-retries <N>` | transient durable status GET retries (default 3; range 0–8) |  |
| `--concurrency <N>` | release-policy probe limit (default 2; range 1–8) |  |
| `--dry-run` | preview --all or --release-policy probes and required consent without creating tasks or messages |  |
| `--postgres <ENVIRONMENT_KEY>` | verify one managed PostgreSQL binding by environment key |  |
| `--outbound <INTEGRATION_ID>` | verify a configured outbound integration by UUID |  |
| `--object-storage <PREFIX>` | verify one object-storage binding by environment prefix (read access only) |  |
| `--probe-file <FILE>` | read the exact restored object from a checked probe file |  |
| `--object-key <KEY>` | read this exact restored object from the selected deployment |  |
| `--expected-sha256 <BASE64>` | Base64 SHA-256 from the snapshot manifest |  |
| `--expected-bucket <BUCKET>` | expected restored bucket name |  |
| `--expected-endpoint <URL>` | expected HTTPS endpoint of the restored bucket |  |
| `--expected-region <REGION>` | expected signing region of the restored bucket (default us-east-1) |  |
| `--queue <BINDING>` | verify a safe push queue message on the exact deployment |  |
| `--queue-publish` | consent to safe queue messages; --all also requires --deployment |  |
| `--object-storage-write` | opt into storage upload and cleanup (plus download for read/write); --all requires --deployment |  |
| `--object-storage-probe <PREFIX=FILE>` | use a checked restore probe in a durable release-policy run (repeatable) |  |
| `--release <ID|vN>` | exact live deployment to verify, including zero-traffic candidates (also --deployment) |  |
| `--poll-interval <D>` | status polling interval while the canary runs |  |
| `--wait-timeout <D>` | maximum time to wait for canaries; bounds the entire --release-policy workflow |  |

Examples:

```sh
gregale app binding verify my-api billing
gregale app binding verify my-api --all
gregale app binding verify my-api --release v12 --all
gregale app binding verify my-api --all --release v12 --dry-run --json
gregale app binding verify my-api --postgres DATABASE_URL
gregale app binding verify my-api --object-storage GREGALE_S3_ASSETS
gregale app binding verify my-api --release v12 --release-policy --dry-run --json
gregale app binding verify my-api --release v12 --release-policy --object-storage-write --json
```

### app deploy-token

Manage per-app deploy tokens for CI

When MFA is enabled, browser token creation or rotation needs verification from the last 5 minutes. CLI bearer credentials retain their configured scopes.

#### app deploy-token list

List an app&#39;s deploy tokens

`gregale app deploy-token list --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app the tokens deploy | required |

#### app deploy-token create

Mint a deploy token (shown once)

`gregale app deploy-token create [--agent] [--scopes <SCOPES>] --app <SLUG> [--label <LABEL>] [--expires-at <RFC3339>]`

| Flag | Meaning | |
|---|---|---|
| `--agent` | mint an app-bound headless MCP credential |  |
| `--scopes <SCOPES>` | comma-separated app-agent scopes (requires --agent) |  |
| `--app <SLUG>` | app the token deploys | required |
| `--label <LABEL>` | label shown in the list, for example the CI system |  |
| `--expires-at <RFC3339>` | expiry as an RFC3339 time (default 90 days) |  |

Examples:

```sh
gregale app deploy-token create --app my-api --label github-actions
```

#### app deploy-token rotate

Replace a deploy token; the old one stops working

`gregale app deploy-token rotate --app <SLUG> [--label <LABEL>] [--expires-at <RFC3339>] <token-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app the token deploys | required |
| `--label <LABEL>` | label for the replacement (default: the old label) |  |
| `--expires-at <RFC3339>` | expiry as an RFC3339 time (default 90 days) |  |

#### app deploy-token delete

Revoke a deploy token

`gregale app deploy-token delete --app <SLUG> <token-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app the token deploys | required |

### app streaming-cap

Show app streaming classification

`gregale app streaming-cap <slug>`

### app get

Show an app&#39;s settings and status

`gregale app get [<app>]`

### app update

Change an app&#39;s settings

`gregale app update [--concurrency] [--env <SLUG>] [--visibility <public|internal>] [--size <SIZE>] [--profile <SIZE>] [--ram <MB>] [--cpu-millicores <250|500|1000>] [--max-concurrency <N>] [--concurrency-overflow <value>] [--max-queue-depth <N>] [--max-queue-wait <DURATION>] [--max-queue-wait-ms <N>] [--wake-max-queue-depth <N>] [--wake-max-queue-wait-seconds <N>] [--idle <SEC>] [--request-timeout <SEC>] [--function-concurrency <N>] [--revision-pin-ttl <DURATION>] [--require-signed <true|false>] [--security-policy <value>] [--basic-user <USER>] [--basic-pass <PASS>] [--min <N>] [--autoscale-target-rps <N>] [--autoscale-target-cpu-pct <1..100>] [--warm-snapshot] [--no-warm-snapshot] [--warm-snapshot-min-requests <N>] [--warm-snapshot-min-ms <MS>] [--warm-pool-size <N>] [--eviction-priority <best_effort|reserved>] [--require-authn] [--no-require-authn] [--platform-tenant-required] [--no-platform-tenant-required] [--maintenance] [--no-maintenance] [--streaming-enabled] [--no-streaming-enabled] [--websocket-enabled] [--no-websocket] [--route-metrics] [--no-route-metrics] [--consumer-auth-mode <optional|required>] [--only-declared-routes] [--no-only-declared-routes] [--head-wakes[=true|false]] [--ports <[NAME=]tcp|udp:PORT[:internal],...>] [--crawler-policy <wake|cached|block>] [--pre-auth <off|observe|enforce>] [--pre-auth-rps <N>] [--pre-auth-burst <N>] [--release-policy <safe|fast|immediate>] [--release-probe-paths <PATH,PATH>] [--health-path <PATH>] [--health-path-wakes] [--no-health-path-wakes] [--request-rate-limit-rps <N>] [--request-rate-limit-burst <N>] [--cors-default] [--no-cors-default] [--cors-default-origins <ORIGINS>] [--session-affinity] [--no-session-affinity] [--version-affinity-cookie <NAME>] [--version-affinity-managed-cookie] [--no-version-affinity-managed-cookie] [--robots-txt-file <PATH>] [--default-robots-txt] [--favicon-file <PATH>] [--no-favicon] [--app-protocol <http1|http2|grpc>] [--public-auth <open|bearer|basic|ip_allowlist|internal_only>] [--ip-allowlist <CIDR>]... [--overflow-node <NAME>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--concurrency` | print only the per-VM concurrency bound for the app&#39;s plan |  |
| `--env <SLUG>` | read or edit this project environment (also --environment) |  |
| `--visibility <public|internal>` | set public edge exposure | one of `public` · `internal` |
| `--size <SIZE>` | set RAM/CPU resource size | one of `micro` · `small` · `medium` · `large` · `xlarge` |
| `--profile <SIZE>` | deprecated: use --size |  |
| `--ram <MB>` | set RAM in MB |  |
| `--cpu-millicores <250|500|1000>` | cap CPU at 250 or 500 millicores; 1000 (the default) leaves it uncapped | one of `250` · `500` · `1000` |
| `--max-concurrency <N>` | set the maximum instances (replicas) the app scales to |  |
| `--concurrency-overflow <value>` | set saturated concurrency behavior | one of `queue` · `drop` |
| `--max-queue-depth <N>` | set maximum queued requests (0 uses plan default) |  |
| `--max-queue-wait <DURATION>` | set queue wait, e.g. 750ms (0 uses plan default); excludes --max-queue-wait-ms |  |
| `--max-queue-wait-ms <N>` | set queue wait in milliseconds (0 uses plan default); excludes --max-queue-wait |  |
| `--wake-max-queue-depth <N>` | set per-app cold-wake waiter cap |  |
| `--wake-max-queue-wait-seconds <N>` | set per-app cold-wake wait budget |  |
| `--idle <SEC>` | set idle timeout in seconds |  |
| `--request-timeout <SEC>` | set per-app request timeout in seconds |  |
| `--function-concurrency <N>` | set requests one Node/Python function worker serves at once |  |
| `--revision-pin-ttl <DURATION>` | revision pin lifetime; 0 disables, maximum 168h |  |
| `--require-signed <true|false>` | require signed images on deploy | one of `true` · `false` |
| `--security-policy <value>` | deploy posture policy | one of `off` · `warn` · `enforce` |
| `--basic-user <USER>` | basic-auth username (required with --public-auth=basic) |  |
| `--basic-pass <PASS>` | basic-auth password (required with --public-auth=basic) |  |
| `--min <N>` | set minimum warm instances (Pro/Scale; 0 scales to zero) |  |
| `--autoscale-target-rps <N>` | set per-instance RPS scale-up target; 0 disables |  |
| `--autoscale-target-cpu-pct <1..100>` | set per-instance CPU scale-up target; 0 disables |  |
| `--warm-snapshot` | enable the warm-snapshot tier |  |
| `--no-warm-snapshot` | disable the warm-snapshot tier |  |
| `--warm-snapshot-min-requests <N>` | set the warm-snapshot request threshold |  |
| `--warm-snapshot-min-ms <MS>` | set the warm-snapshot ready-time threshold |  |
| `--warm-pool-size <N>` | set the paused warm-pool size |  |
| `--eviction-priority <best_effort|reserved>` | set the app eviction tier | one of `best_effort` · `reserved` |
| `--require-authn` | require a Gregale bearer token on every request (Pro/Scale only) |  |
| `--no-require-authn` | disable the per-deployment token requirement |  |
| `--platform-tenant-required` | require verified customer identity on app traffic (Hobby and above) |  |
| `--no-platform-tenant-required` | allow app traffic without verified customer identity |  |
| `--maintenance` | answer every request 503; deliveries wait |  |
| `--no-maintenance` | resume normal request handling |  |
| `--streaming-enabled` | enable streamed responses (plan eligibility is checked by the API) |  |
| `--no-streaming-enabled` | use buffered responses |  |
| `--websocket-enabled` | allow WebSocket upgrade forwarding (plan eligibility is checked by the API) |  |
| `--no-websocket` | disable WebSocket upgrade forwarding |  |
| `--route-metrics` | enable per-route gateway metrics (plan eligibility is checked by the API) |  |
| `--no-route-metrics` | disable per-route gateway metrics |  |
| `--consumer-auth-mode <optional|required>` | end-customer API-key policy: optional\|required | one of `optional` · `required` |
| `--only-declared-routes` | reject undeclared paths before waking the app (OpenAPI or explicit route list); the edge-answered health path stays reachable |  |
| `--no-only-declared-routes` | disable the declared-route pre-wake gate |  |
| `--head-wakes[=true|false]` | wake a parked app for HEAD / | one of `true` · `false` |
| `--ports <[NAME=]tcp|udp:PORT[:internal],...>` | declare TCP/UDP listeners (unnamed ones are named tcp-PORT / udp-PORT); none clears |  |
| `--crawler-policy <wake|cached|block>` | monitor/crawler wake policy | one of `wake` · `cached` · `block` |
| `--pre-auth <off|observe|enforce>` | per-source pre-auth limit mode; enforce first prints the 24h readiness check | one of `off` · `observe` · `enforce` |
| `--pre-auth-rps <N>` | pre-auth requests per second per source |  |
| `--pre-auth-burst <N>` | pre-auth burst per source |  |
| `--release-policy <safe|fast|immediate>` | default rollout for production releases | one of `safe` · `fast` · `immediate` |
| `--release-probe-paths <PATH,PATH>` | GET paths (at most 3) the default rollout probe checks instead of /; empty restores / |  |
| `--health-path <PATH>` | set the monitor-facing health path |  |
| `--health-path-wakes` | allow health probes to wake the app |  |
| `--no-health-path-wakes` | answer health probes without waking the app |  |
| `--request-rate-limit-rps <N>` | app-wide request rate limit per second; 0 restores the plan default |  |
| `--request-rate-limit-burst <N>` | app-wide request burst; 0 restores the plan default |  |
| `--cors-default` | answer CORS for --cors-default-origins when no CORS edge rule matches |  |
| `--no-cors-default` | turn the default CORS answer off |  |
| `--cors-default-origins <ORIGINS>` | comma-separated origins for the default CORS answer; empty clears |  |
| `--session-affinity` | route a client to the same running instance (best effort) |  |
| `--no-session-affinity` | turn session affinity off |  |
| `--version-affinity-cookie <NAME>` | cookie that pins a client to a release; empty turns it off |  |
| `--version-affinity-managed-cookie` | let Gregale set the version-affinity cookie |  |
| `--no-version-affinity-managed-cookie` | stop Gregale setting the version-affinity cookie |  |
| `--robots-txt-file <PATH>` | serve this file as /robots.txt at the edge |  |
| `--default-robots-txt` | restore the platform&#39;s allow-all /robots.txt |  |
| `--favicon-file <PATH>` | serve this icon as /favicon.ico at the edge |  |
| `--no-favicon` | remove the app&#39;s edge favicon |  |
| `--app-protocol <http1|http2|grpc>` | set the wire-protocol selector | one of `http1` · `http2` · `grpc` |
| `--public-auth <open|bearer|basic|ip_allowlist|internal_only>` | set public URL authentication; internal_only admits Gregale internal services, ip_allowlist is Pro+ | one of `open` · `bearer` · `basic` · `ip_allowlist` · `internal_only` |
| `--ip-allowlist <CIDR>` | allow a CIDR through the public URL; repeat for multiple ranges; requires --public-auth ip_allowlist |  |
| `--overflow-node <NAME>` | set or clear the preferred overflow compute node |  |

### app health

Check serving health and readiness

`gregale app health [--project <PROJECT>] [--check] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [--history] [--limit <N>] [--cursor <CURSOR>] [--env <SLUG>] [--explain] [--errors] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--project <PROJECT>` | check every app of this project instead of one |  |
| `--check` | single read; exit 0 only for a fresh healthy default-scope assessment; excludes wait and history options |  |
| `--wait` | wait for a fresh healthy default-scope assessment |  |
| `--timeout <DURATION>` | maximum wait (default 2m; requires --wait) |  |
| `--poll-interval <DURATION>` | poll interval (default 2s; 1s to 1h; requires --wait) |  |
| `--history` | show recorded health changes; excludes --wait |  |
| `--limit <N>` | history page size |  |
| `--cursor <CURSOR>` | history cursor (also --before) |  |
| `--env <SLUG>` | assess this project environment instead of the default scope; excludes history options (also --environment) |  |
| `--explain` | explain health from runtime, release, data and scaling (what inspect shows); stands alone |  |
| `--errors` | explain the latest failed deployment (what inspect --errors shows); stands alone |  |

Examples:

```sh
gregale app health my-api --wait --timeout 2m
```

### app scale

Preview or change resources and settings

`gregale app scale [--interactive] [--plan] [--out <PATH>] [--postgres-pool-max <N>] [--apply <PATH>] [--confirm] [--env <SLUG>] [--size <SIZE>] [--profile <SIZE>] [--ram <MB>] [--suggest] [--apply-split] [--split-status] [--undo-split <ID>] [--cpu-millicores <250|500|1000>] [--max-concurrency <N>] [--concurrency-overflow <POLICY>] [--max-queue-depth <N>] [--max-queue-wait <DURATION>] [--max-queue-wait-ms <MS>] [--wake-max-queue-depth <N>] [--wake-max-queue-wait-seconds <SECONDS>] [--idle <SECONDS>] [--request-timeout <SECONDS>] [--min <N>] [--autoscale-target-rps <N>] [--autoscale-target-cpu-pct <1..100>] [--warm-snapshot] [--no-warm-snapshot] [--warm-snapshot-min-requests <N>] [--warm-snapshot-min-ms <MS>] [--warm-pool-size <N>] [--require-authn] [--no-require-authn] [--head-wakes[=true|false]] [--crawler-policy <POLICY>] [--health-path <PATH>] [--health-path-wakes] [--no-health-path-wakes] [--app-protocol <PROTOCOL>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose settings with a preview and confirmation; accepts only --environment |  |
| `--plan` | show changes and supported plan effects without applying them |  |
| `--out <PATH>` | write a reusable plan JSON to a new file (requires --plan) |  |
| `--postgres-pool-max <N>` | total PostgreSQL connections per replica per bound database, 1–1000 (requires --plan and --max-concurrency) |  |
| `--apply <PATH>` | apply a saved scale plan JSON file |  |
| `--confirm` | confirm applying the saved plan (requires --apply) |  |
| `--env <SLUG>` | edit desired workload settings in a project environment (also --environment) |  |
| `--size <SIZE>` | RAM/CPU resource size | one of `micro` · `small` · `medium` · `large` · `xlarge` |
| `--profile <SIZE>` | deprecated: use --size |  |
| `--ram <MB>` | RAM in MB |  |
| `--suggest` | suggest moving a heavy route to its own app, from route resource peaks |  |
| `--apply-split` | with --suggest: create the route&#39;s app, route the path to it and size the app down |  |
| `--split-status` | show the app&#39;s route splits |  |
| `--undo-split <ID>` | reverse a finished route split |  |
| `--cpu-millicores <250|500|1000>` | cap CPU at 250 or 500 millicores; 1000 (the default) leaves it uncapped | one of `250` · `500` · `1000` |
| `--max-concurrency <N>` | maximum instances (replicas) the app scales to |  |
| `--concurrency-overflow <POLICY>` | saturated concurrency behavior | one of `queue` · `drop` |
| `--max-queue-depth <N>` | maximum queued requests at warm saturation |  |
| `--max-queue-wait <DURATION>` | maximum warm-saturation wait |  |
| `--max-queue-wait-ms <MS>` | maximum queued concurrency wait |  |
| `--wake-max-queue-depth <N>` | per-app cold-wake waiter cap |  |
| `--wake-max-queue-wait-seconds <SECONDS>` | per-app cold-wake wait budget |  |
| `--idle <SECONDS>` | idle timeout |  |
| `--request-timeout <SECONDS>` | per-app request timeout |  |
| `--min <N>` | minimum warm instances |  |
| `--autoscale-target-rps <N>` | per-instance RPS scale-up target |  |
| `--autoscale-target-cpu-pct <1..100>` | per-instance CPU scale-up target |  |
| `--warm-snapshot` | enable warm-snapshot tier |  |
| `--no-warm-snapshot` | disable warm-snapshot tier |  |
| `--warm-snapshot-min-requests <N>` | warm-snapshot minimum request gate |  |
| `--warm-snapshot-min-ms <MS>` | warm-snapshot ready-time gate |  |
| `--warm-pool-size <N>` | paused warm-pool size |  |
| `--require-authn` | require a bearer token on each request |  |
| `--no-require-authn` | remove the bearer-token requirement |  |
| `--head-wakes[=true|false]` | wake a parked app for HEAD requests | one of `true` · `false` |
| `--crawler-policy <POLICY>` | monitor/crawler wake policy | one of `wake` · `cached` · `block` |
| `--health-path <PATH>` | monitor-facing health path |  |
| `--health-path-wakes` | allow health probes to wake the app |  |
| `--no-health-path-wakes` | answer health probes without waking |  |
| `--app-protocol <PROTOCOL>` | wire-protocol selector | one of `http1` · `http2` · `grpc` |

Examples:

```sh
gregale app scale my-api --interactive
gregale app scale my-api --plan --ram 512 --out scale-change.json
gregale app scale my-api --apply scale-change.json --confirm
```

### app scaling

Read, guard or recover scaling configuration; prints JSON

`gregale app scaling [--env <ENV>] [--receipt <UUID>] [--request-id <UUID>] [--expected-revision <REVISION>] [--expected-app-id <UUID>] [--expected-environment-id <UUID>] [--ram <MB>] [--cpu-millicores <MILLICORES>] [--max-concurrency <COUNT>] [--min <COUNT>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--env <ENV>` | named project environment (also --environment) |  |
| `--receipt <UUID>` | recover a request receipt without writing |  |
| `--request-id <UUID>` | stable UUID reused with the original write body |  |
| `--expected-revision <REVISION>` | reviewed scaling revision |  |
| `--expected-app-id <UUID>` | immutable app UUID required for writes |  |
| `--expected-environment-id <UUID>` | immutable environment UUID required for named writes |  |
| `--ram <MB>` | RAM in MB |  |
| `--cpu-millicores <MILLICORES>` | CPU cap: 250 or 500 millicores, or 1000 for none |  |
| `--max-concurrency <COUNT>` | most instances the app runs at once |  |
| `--min <COUNT>` | minimum warm instance count, including zero |  |

Examples:

```sh
gregale app scaling my-api
gregale app scaling my-api --expected-app-id 612e5aba-cd70-49e7-b29a-e5f73c29dcf2 --expected-revision 3 --request-id 4ed5f921-9eae-4bd0-a7ab-f851d38f745b --ram 512
gregale app scaling my-api --receipt 4ed5f921-9eae-4bd0-a7ab-f851d38f745b
```

### app costs

Show this app&#39;s attributed usage costs and source coverage

`gregale app costs [--month <YYYY-MM>] [--json] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--month <YYYY-MM>` | UTC usage month (defaults to current) |  |
| `--json` | Print the machine-readable app cost report |  |

Examples:

```sh
gregale app costs my-api
gregale app costs my-api --month 2026-10 --json
```

### app rename

Rename an app; the old hostname stops routing

`gregale app rename [<app>] <new-slug>`

Examples:

```sh
gregale app rename my-api my-api-v2
```

### app restart

Restart from a snapshot or fresh configuration

`gregale app restart [status] [--project <PROJECT>] [--fresh] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--project <PROJECT>` | restart every app of this project instead of one |  |
| `--fresh` | cold-boot replacements with current runtime configuration |  |
| `--wait` | wait for processing; requires --fresh |  |
| `--timeout <DURATION>` | client deadline (default 10m) |  |
| `--poll-interval <DURATION>` | status polling interval (default 2s) |  |
| `--json` | print the accepted ID or last observed restart receipt |  |

#### app restart status

Follow an accepted fresh restart without submitting another request

`gregale app restart status --wake-id <UUID> [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [--json] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--wake-id <UUID>` | accepted fresh restart UUID | required |
| `--wait` | wait for processing completion, separately from application health |  |
| `--timeout <DURATION>` | client deadline (default 10m) |  |
| `--poll-interval <DURATION>` | status polling interval (default 2s) |  |
| `--json` | print the last observed restart receipt |  |

### app egress-allowlist

Inspect or update the outbound CIDR allowlist

#### app egress-allowlist show

Show the current app egress policy

`gregale app egress-allowlist show [<app>]`

#### app egress-allowlist add

Add one allowed destination

`gregale app egress-allowlist add [<app>] <cidr>`

#### app egress-allowlist remove

Remove one allowed destination

`gregale app egress-allowlist remove [<app>] <cidr>`

#### app egress-allowlist clear

Clear the configured egress policy

`gregale app egress-allowlist clear [<app>]`

### app egress-ports

Inspect or update the extra outbound TCP ports (Pro/Scale)

#### app egress-ports show

Show the current app egress policy

`gregale app egress-ports show [<app>]`

#### app egress-ports add

Add one allowed destination

`gregale app egress-ports add [<app>] <port>`

#### app egress-ports remove

Remove one allowed destination

`gregale app egress-ports remove [<app>] <port>`

#### app egress-ports clear

Clear the configured egress policy

`gregale app egress-ports clear [<app>]`

### app network

Inspect networking or manage private-network attachments

#### app network show

Show network configuration and captured upstream telemetry

`gregale app network show [<app>]`

#### app network doctor

Check observed network health without sending probe traffic

`gregale app network doctor [<app>]`

#### app network blocked

List blocked outbound connections, with why and how to allow each

`gregale app network blocked [--since <DURATION>] [--limit <N>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | how far back to look (1h, 24h, 7d; at most 7d) |  |
| `--limit <N>` | most destinations to list (1..200) |  |

### app traffic-status

Show policy convergence and fresh gateway traffic wiring

`gregale app traffic-status [<app>]`


## sandbox

Run code in disposable sandboxes and inspect past runs

`gregale sandbox [<subcommand>] <id>`

### sandbox workflow

Show workflow status or manage an agent-owned Runs plan

`gregale sandbox workflow <retry|watch|run> <workflow-id>`

#### sandbox workflow retry

Create an explicit rerun of failed branches

`gregale sandbox workflow retry [--repeat-steps <LABELS>] <pipeline-id> <new-workflow-id> <original-manifest.json>`

| Flag | Meaning | |
|---|---|---|
| `--repeat-steps <LABELS>` | acknowledge every previously started affected step |  |

#### sandbox workflow watch

Watch durable pipeline progress without cancelling work

`gregale sandbox workflow watch [--after <CURSOR>] <pipeline-id>`

| Flag | Meaning | |
|---|---|---|
| `--after <CURSOR>` | resume after this durable event sequence (default 0) |  |

#### sandbox workflow run

Run, resume, or preview a disposable Runs plan

`gregale sandbox workflow run --manifest <PLAN.json> [--managed] [--dry-run] [--poll-interval <D>] [--wait-timeout <D>]`

| Flag | Meaning | |
|---|---|---|
| `--manifest <PLAN.json>` | JSON workflow plan file | required |
| `--managed` | continue a bounded Run DAG on the control plane after this client exits |  |
| `--dry-run` | validate and preview without creating Runs |  |
| `--poll-interval <D>` | status polling interval |  |
| `--wait-timeout <D>` | maximum client wait duration |  |

Examples:

```sh
gregale sandbox workflow run --manifest incident.json --json
```

### sandbox run

Run code, or one command from an image, in a disposable sandbox

`gregale sandbox run [--customer-ref <REF>] [--image <REF>] [--interactive] [--tty] [--entrypoint <CMD|FILE>] [--env <KEY[=VALUE]>] [--env-file <FILE>] [--user <USER>] [--workdir <DIR>] [--registry-username <USER>] [--registry-password-stdin] [--docker-config <PATH>] [--ram <MB>] [--timeout <D>] [--pull <P>] [--detach] [--workflow-id <ID>] [--step-label <LABEL>] [--idempotency-key <KEY>] [--execution-class <CLASS>] [--environment <UUID>] [--profile <P>] [--runtime <R>] [--source <CODE>] [--file <PATH>] [--input <J|@file|->] [--timeout-ms <N>] [--memory-mb <N>] [--cpu-millicores <N>] [--ephemeral-disk-mb <N>] [--max-output-bytes <N>] [--input-file <PATH=LOCAL_FILE>] [--artifact-storage <MODE>] [--max-artifact-bytes <BYTES>] [--input-schema <PATH>] [--result-schema <PATH>] [--output-file <PATH>] [--output-dir <DIR>] [--wait] [--follow] [--poll-interval <D>] [--wait-timeout <D>]`

| Flag | Meaning | |
|---|---|---|
| `--customer-ref <REF>` | customer attribution; bindings determine narrow caller identity |  |
| `--image <REF>` | run one command from this OCI image in a fresh microVM; arguments after the flags replace the image CMD; the image can also be the first positional argument |  |
| `--interactive` | with --image, attach stdin and relay the session until the command exits (-i) |  |
| `--tty` | with --image --interactive, give the command a terminal (-t; -it for both) |  |
| `--entrypoint <CMD|FILE>` | with --image, override the image ENTRYPOINT; with --dir, the bundle file to execute |  |
| `--env <KEY[=VALUE]>` | with --image, KEY=VALUE environment variable, or KEY to pass the local value (repeatable; -e) |  |
| `--env-file <FILE>` | with --image, read KEY=VALUE lines from a file, docker env-file format (repeatable) |  |
| `--user <USER>` | with --image, run as name\|uid[:group\|gid] instead of the image USER (-u) |  |
| `--workdir <DIR>` | with --image, absolute working directory instead of the image WORKDIR (-w) |  |
| `--registry-username <USER>` | with --image, username for a private registry; the password comes from --registry-password-stdin, $GREGALE_REGISTRY_PASSWORD or a prompt |  |
| `--registry-password-stdin` | with --registry-username, read the registry password or token from stdin |  |
| `--docker-config <PATH>` | with --image, use the credentials `docker login` stored for the image&#39;s registry, from this config.json or its directory, including credential helpers |  |
| `--ram <MB>` | with --image, memory in MB (default: Job default) |  |
| `--timeout <D>` | with --image, task deadline (default: the plan&#39;s Job ceiling) |  |
| `--pull <P>` | with --image, re-pull a cached tag (always) or reuse it (missing) | one of `missing` · `always` |
| `--detach` | with --image, queue the run and print its id without waiting (-d); otherwise output streams live |  |
| `--workflow-id <ID>` | caller-generated workflow grouping id |  |
| `--step-label <LABEL>` | short label for this step within --workflow-id |  |
| `--idempotency-key <KEY>` | with source Runs, stable key for retrying the same submission |  |
| `--execution-class <CLASS>` | standard or extended (up to five minutes) | one of `standard` · `extended` |
| `--environment <UUID>` | immutable ready dependency environment ID |  |
| `--profile <P>` | preinstalled dependencies (data requires python313) | one of `standard` · `python-data-v1` |
| `--runtime <R>` | runtime (node22\|node24\|python312\|python313) | one of `node22` · `node24` · `python312` · `python313` |
| `--source <CODE>` | inline source code |  |
| `--file <PATH>` | source file (regular file only) |  |
| `--input <J|@file|->` | JSON input (inline \| @file \| -) |  |
| `--timeout-ms <N>` | execution timeout |  |
| `--memory-mb <N>` | memory limit |  |
| `--cpu-millicores <N>` | CPU limit |  |
| `--ephemeral-disk-mb <N>` | ephemeral scratch size |  |
| `--max-output-bytes <N>` | combined output cap |  |
| `--input-file <PATH=LOCAL_FILE>` | data file below context.input_dir (repeatable) |  |
| `--artifact-storage <MODE>` | inline or stored output files |  |
| `--max-artifact-bytes <BYTES>` | stored output byte budget |  |
| `--input-schema <PATH>` | input JSON Schema file |  |
| `--result-schema <PATH>` | result JSON Schema file |  |
| `--output-file <PATH>` | output file below context.output_dir to export (repeatable) |  |
| `--output-dir <DIR>` | save artifacts locally; implies --wait |  |
| `--wait` | wait for terminal result |  |
| `--follow` | stream live output while waiting (also --watch) |  |
| `--poll-interval <D>` | status polling interval with --wait |  |
| `--wait-timeout <D>` | maximum client wait duration |  |

Examples:

```sh
gregale sandbox run --runtime python313 --source 'def main(input, context): return 42'
gregale sandbox run --runtime node22 --file ./script.js
gregale sandbox run --image alpine echo hello
gregale sandbox run --image python:3.12-slim -e MODE=batch python -c 'print(42)'
gregale sandbox run -it --image alpine sh
gregale sandbox run -u nobody -w /data --env-file .env alpine env
printf '%s' "$TOKEN" | gregale sandbox run --registry-username ci --registry-password-stdin ghcr.io/acme/tool:1.4 --version
gregale sandbox run --docker-config ~/.docker ghcr.io/acme/tool:1.4 --version
```

### sandbox list

List runs

`gregale sandbox list [--limit <N>] [--offset <N>] [--status <STATUS>] [--workflow-id <ID>]`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | maximum number of runs (1..200) |  |
| `--offset <N>` | number of matching runs to skip |  |
| `--status <STATUS>` | filter by lifecycle status | one of `queued` · `restoring` · `running` · `succeeded` · `failed` · `timed_out` · `out_of_memory` · `cancelled` |
| `--workflow-id <ID>` | filter by caller-generated workflow id |  |

### sandbox capabilities

Show which runtimes isolated runs can use on your plan

### sandbox artifacts

Save output artifacts from a successful run

`gregale sandbox artifacts [--output-dir <DIR>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--output-dir <DIR>` | local destination (required) |  |

### sandbox get

Show one run

`gregale sandbox get <id>`

### sandbox status

Show one run (alias for get)

`gregale sandbox status <id>`

### sandbox cancel

Cancel one run

`gregale sandbox cancel <id>`


## invocation

Run apps and functions, inspect calls and wait for results

`gregale invocation [<subcommand>]`

### invocation run

Call an app or function once to smoke-test it

`gregale invocation run [--async] [--wait] [--timeout <DURATION>] [--interval <DURATION>] [--idempotency-key <KEY>] [--payload <J|@file|->] [--method <METHOD>] [--path <PATH>] [--on-success-webhook <ID>] [--on-failure-webhook <ID>] [--work-policy <NAME>] [--work-key <JSON>] [--work-fairness-key <JSON>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--async` | enqueue once and return status_url unless --wait |  |
| `--wait` | wait for the invocation result; implies --async |  |
| `--timeout <DURATION>` | local wait duration (default 0: until Ctrl-C); requires --wait |  |
| `--interval <DURATION>` | time between status checks (default 1s); requires --wait |  |
| `--idempotency-key <KEY>` | stable key for retrying the same submission within server retention; requires --async or --wait |  |
| `--payload <J|@file|->` | JSON payload (inline \| @file \| -) |  |
| `--method <METHOD>` | HTTP method (default POST, or the function handler&#39;s) |  |
| `--path <PATH>` | URL path (default /, or the function handler&#39;s) |  |
| `--on-success-webhook <ID>` | app webhook id for completed invocation callbacks |  |
| `--on-failure-webhook <ID>` | app webhook id for failed or dead-lettered callbacks |  |
| `--work-policy <NAME>` | named app work policy for async invocation |  |
| `--work-key <JSON>` | JSON scalar application key for async invocation |  |
| `--work-fairness-key <JSON>` | JSON scalar fairness group for async invocation |  |

Examples:

```sh
gregale invocation run api --wait --timeout 2m --payload @request.json
```

Reuse an idempotency key only with the same async request within the server&#39;s 24-hour replay window. Use a new key for new work.

### invocation watch

Watch async invocations finish across your account in real time

`gregale invocation watch [--app <slug>] [--include-stateless] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | filter to a single app slug (optional) |  |
| `--include-stateless` | also print stateless.advisory frames (default: hide) |  |

This shows invocation results, not app output or HTTP requests; for those, run `gregale logs --follow`.

### invocation list

List invocations

`gregale invocation list [--limit <N>] [--cursor <CURSOR>] [--before <CURSOR>] [--all] [--stream] [--output <PATH>] [--progress <MODE>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size (1-100, default 50) |  |
| `--cursor <CURSOR>` | opaque cursor from a prior page |  |
| `--before <CURSOR>` | alias for --cursor |  |
| `--all` | walk every page using --limit and --cursor |  |
| `--stream` | emit JSON Lines as pages arrive; stdout requires --json --all |  |
| `--output <PATH>` | publish a new JSON Lines file after all pages complete; requires --all |  |
| `--progress <MODE>` | export progress on stderr; requires --all --output | one of `off` · `plain` · `ndjson` |
| `--timeout <DURATION>` | overall list read budget including page requests and retries (positive duration) |  |

### invocation get

Show or recover one invocation

`gregale invocation get [--replay] [--replay-keyed] <id>`

| Flag | Meaning | |
|---|---|---|
| `--replay` | re-issue failed unkeyed work |  |
| `--replay-keyed` | recover failed keyed work in its captured policy lane |  |

### invocation wait

Wait for one invocation to finish (exit 124 on timeout, 130 on Ctrl-C)

`gregale invocation wait [--timeout <D>] [--interval <D>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--timeout <D>` | stop waiting without canceling the invocation (0 waits indefinitely) |  |
| `--interval <D>` | time between status checks (default 1s) |  |


## function

Generate typed clients for calls between a project&#39;s functions

`gregale function [<subcommand>]`

### function types

Write each function&#39;s typed client from its project&#39;s schemas

`gregale function types [--path <DIR>] [--check]`

| Flag | Meaning | |
|---|---|---|
| `--path <DIR>` | functions project directory (default: the current one) |  |
| `--check` | write nothing; exit 1 when a generated file is missing or out of date |  |

Examples:

```sh
gregale function types
gregale function types --check
```

Node functions get gregale-functions.d.ts and Python functions get gregale_functions.py in their root, typed for the functions they may call.

gregale deploy refreshes files that already exist when a schema changed; --check fails without writing, for CI.


## env

Set, list and sync an app&#39;s sealed variables

`gregale env [<subcommand>]`

### env set

Set a sealed secret

`gregale env set [--wait-for-ack] [--timeout <DURATION>] [--dry-run] [--app <slug>] [--interactive] [--from-stdin] [--file <PATH>] [--env <SCOPE>] [--class <CLASS>] [--build-only] [--restart] [--no-guard] [--plain] [--rotate-every <INTERVAL>] [<slug>] [<KEY=VALUE>...]`

| Flag | Meaning | |
|---|---|---|
| `--wait-for-ack` | wait for application acknowledgements for all updated keys |  |
| `--timeout <DURATION>` | restart and acknowledgement wait limit after saving (default 2m; requires --wait-for-ack) |  |
| `--dry-run` | validate local input and preview keys and runtime options without API requests or changes |  |
| `--app <slug>` | app slug (defaults to linked project app) |  |
| `--interactive` | enter hidden values and confirm names, scope, and retention before saving |  |
| `--from-stdin` | read KEY=VALUE pairs from stdin |  |
| `--file <PATH>` | read a private KEY=VALUE file; excludes stdin, interactive input, and positional pairs |  |
| `--env <SCOPE>` | env scope to write (defaults to linked project environment) (also --scope) |  |
| `--class <CLASS>` | persistent by default; ephemeral values make every wake a slower cold start; build values reach builds only, never the app; omission keeps an existing class | one of `persistent` · `ephemeral` · `build` |
| `--build-only` | same as --class build: only builds read the secret (Compose build.secrets); the running app never receives it |  |
| `--restart` | restart the app and apply updated secrets now |  |
| `--no-guard` | do not open a config guard for this change |  |
| `--plain` | store KEY=VALUE as a readable, non-secret variable (shown by env list); refuses values that look like credentials |  |
| `--rotate-every <INTERVAL>` | also set a rotation policy for each key, such as 90d |  |

Examples:

```sh
gregale env set --file secrets.env --dry-run
gregale env set --app my-api --interactive
gregale env set --app my-api DATABASE_URL="$DATABASE_URL"
printf '%s\n' "DATABASE_URL=$DATABASE_URL" | gregale env set --app my-api --from-stdin
gregale env set --app my-api DATABASE_URL="$DATABASE_URL" --restart
gregale env set --app my-api SESSION_TOKEN="$SESSION_TOKEN" --class ephemeral
gregale env set --app my-api NPM_TOKEN="$NPM_TOKEN" --build-only
```

### env unset

Remove named secrets or plain variables (alias: rm)

`gregale env unset [--dry-run] [--interactive] [--app <slug>] [--env <SCOPE>] [--restart] [--wait-for-ack] [--timeout <DURATION>] [--no-guard] [--purge-history] [--plain] [--yes] [<KEY>...]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | validate local input and preview keys and runtime options without API requests or changes |  |
| `--interactive` | choose a secret name, review scope and runtime options, and confirm removal |  |
| `--app <slug>` | app slug (defaults to linked project app) |  |
| `--env <SCOPE>` | env scope to delete from (defaults to linked project environment) (also --scope) |  |
| `--restart` | restart the app so running instances drop the removed secret now |  |
| `--wait-for-ack` | wait until every active authorized runtime confirms it removed the secret |  |
| `--timeout <DURATION>` | maximum time to wait for runtime acknowledgements (requires --wait-for-ack) |  |
| `--no-guard` | do not open a config guard for this change |  |
| `--purge-history` | also delete the key&#39;s retained earlier values (kept 30 days for rollback), e.g. after a leak |  |
| `--plain` | remove plain (readable) variables instead of sealed secrets |  |
| `--yes` | accepted for scripts; removing named keys does not prompt |  |

Examples:

```sh
gregale env unset OLD_TOKEN UNUSED_KEY --dry-run
gregale env unset --app my-api --plain LOG_LEVEL
gregale env unset --app my-api --interactive
gregale env unset --app my-api OLD_API_KEY
gregale env unset --app my-api OLD_API_KEY --env staging
gregale env unset --app my-api OLD_API_KEY --wait-for-ack
gregale env unset --app my-api OLD_API_KEY --restart
```

### env list

List sealed secrets

`gregale env list [--key <KEY>]... [--follow] [--interval <DURATION>] [--timeout <DURATION>] [--delivery-status <STATUS>] [--app <slug>] [--env <SCOPE|__all__>] [--class <CLASS>] [--older-than <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--key <KEY>` | include an exact secret key name (repeatable) |  |
| `--follow` | follow metadata changes; JSON emits snapshot/change/unavailable events (also --watch) |  |
| `--interval <DURATION>` | watch poll interval (1s to 1h; default 5s) |  |
| `--timeout <DURATION>` | watch duration (zero until interrupted); expiry exits 124 |  |
| `--delivery-status <STATUS>` | filter runtime-start delivery; unknown includes missing or inconsistent current-version evidence | one of `delivered` · `pending` · `failed` · `unknown` · `build-only` |
| `--app <slug>` | app slug (defaults to linked project app) |  |
| `--env <SCOPE|__all__>` | env scope filter (defaults to linked project environment) (also --scope) |  |
| `--class <CLASS>` | filter by class (persistent, ephemeral or build) | one of `persistent` · `ephemeral` · `build` |
| `--older-than <DURATION>` | filter to secrets not updated within a duration (for example 90d or 2160h); unknown timestamps are excluded |  |

Examples:

```sh
gregale env list --app my-api
gregale env list --app my-api --env __all__
gregale env list --app my-api --class ephemeral
gregale env list --app my-api --older-than 90d
```

Delivery counts describe runtime-start delivery; runtime reload and application acknowledgement are separate evidence in each row, and delivery does not confirm that the application adopted a value.

### env rotate

Rotate a secret and optionally wait for runtime application

`gregale env rotate [--dry-run] [--app <slug>] [--from-stdin] [--env <SCOPE>] [--restart] [--wait-for-ack] [--timeout <DURATION>] [--undo] [<KEY=VALUE>|<KEY>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | validate local input and preview keys and runtime options without API requests or changes |  |
| `--app <slug>` | app slug (defaults to linked project app) |  |
| `--from-stdin` | read one KEY=VALUE pair from stdin |  |
| `--env <SCOPE>` | env scope to rotate (defaults to linked project environment) (also --scope) |  |
| `--restart` | restart the app and apply the rotated secret now |  |
| `--wait-for-ack` | wait until every active authorized runtime confirms it applied the secret; needs com.gregale.secret-reload-signal, even with --restart |  |
| `--timeout <DURATION>` | maximum time to wait for application acknowledgements (requires --wait-for-ack) |  |
| `--undo` | restore KEY&#39;s previous value from its retained history (kept 30 days) instead of setting a new one |  |

Examples:

```sh
printf '%s\n' "DATABASE_URL=$DATABASE_URL" | gregale env rotate --app my-api --from-stdin --restart --wait-for-ack
printf '%s\n' "DATABASE_URL=$DATABASE_URL" | gregale env rotate --app my-api --from-stdin --env production --restart --wait-for-ack --timeout 5m
gregale env rotate --undo STRIPE_SECRET_KEY --app my-api
```

### env version

Destroy a key&#39;s retained earlier values and keep its current value

#### env version purge

Destroy a key&#39;s retained earlier values and keep its current value

`gregale env version purge [--app <slug>] [--env <SCOPE>] [--yes] <KEY>...`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project app) |  |
| `--env <SCOPE>` | env scope of the keys (defaults to linked project environment) (also --scope) |  |
| `--yes` | confirm without prompting |  |

Examples:

```sh
gregale env version purge STRIPE_SECRET_KEY --app my-api --yes
```

### env audit

Audit secret value age without exposing values

`gregale env audit [--older-than <DURATION>] [--fail-on-stale] [--org <ORG>]`

| Flag | Meaning | |
|---|---|---|
| `--older-than <DURATION>` | report app secrets whose value has not changed within this age instead (for example 90d or 2160h) |  |
| `--fail-on-stale` | exit non-zero when any key is overdue (or, with --older-than, older than the threshold) |  |
| `--org <ORG>` | without --older-than: audit an organization&#39;s keys |  |

Examples:

```sh
gregale env audit
gregale env audit --fail-on-stale --json
gregale env audit --older-than 90d
gregale env audit --older-than 90d --fail-on-stale --json
```

Without --older-than, reports every key with a rotation policy (see `gregale secrets rotation`): app secrets, secret-group values and project environment secrets.

Age is when the value last changed in Gregale, not provider rotation time; platform-managed credentials are skipped.

### env check

Check required secrets and delivery evidence without values

`gregale env check [--app <slug>] [--repo <OWNER/REPO>] [--commit <SHA>] [--env <SCOPE>] [--required <KEY>]... [--required-file <PATH>] [--missing-template <PATH>] [--environments <SCOPE,...|saved>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked app) |  |
| `--repo <OWNER/REPO>` | connected GitHub repository for committed production configuration; use with --commit |  |
| `--commit <SHA>` | full commit SHA for committed production configuration; use with --repo |  |
| `--env <SCOPE>` | single environment scope (defaults to linked environment) (also --scope) |  |
| `--required <KEY>` | required secret key name (repeatable) |  |
| `--required-file <PATH>` | explicit JSON array of required keys; overrides project discovery |  |
| `--missing-template <PATH>` | create a new private dotenv file containing only missing required names with empty values |  |
| `--environments <SCOPE,...|saved>` | compare required names across explicit scopes or saved local scopes; excludes scope/template flags |  |

Examples:

```sh
gregale env check
gregale env check --app my-api --required DATABASE_URL
gregale env check --required-file .gregale/required-secrets.json
```

### env ref

Manage destination-to-source names in a registered environment

#### env ref list

List reference names and shared environment-key quota

`gregale env ref list --app <slug> --env <ENV>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--env <ENV>` | registered project environment (also --environment) | required |

Examples:

```sh
gregale env ref list --app my-api --env production
```

#### env ref set

Select an existing scoped secret; respects Git field ownership

`gregale env ref set --app <slug> --env <ENV> <KEY=secret:NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--env <ENV>` | registered project environment (also --environment) | required |

Examples:

```sh
gregale env ref set --app my-api --env production DATABASE_URL=secret:DATABASE_PRIMARY
```

#### env ref unset

Suppress a secret destination and keep the sealed source

`gregale env ref unset --app <slug> --env <ENV> <KEY>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--env <ENV>` | registered project environment (also --environment) | required |

Examples:

```sh
gregale env ref unset --app my-api --env production DATABASE_URL
```

Applies to a primary workload destination.

### env requirement

Manage local required secret names without reading or changing values

#### env requirement check

Compare required names with a dotenv example offline

`gregale env requirement check [--from-env-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--from-env-file <PATH>` | dotenv example (default: .env.example at the requirements project root); compare names only |  |

Examples:

```sh
gregale env requirement check
gregale env requirement check --from-env-file config/example.env
```

Exits 1 on differences or a missing declaration.

#### env requirement set

Replace the project declaration with validated, deduplicated names

`gregale env requirement set [--dry-run] [--from-env-file <PATH>] [<KEY>...]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview current/proposed names and differences without writing |  |
| `--from-env-file <PATH>` | import key names from a local dotenv file; excludes positional names, never stores values |  |

Examples:

```sh
gregale env requirement set DATABASE_URL API_KEY --dry-run
gregale env requirement set --from-env-file .env.example --dry-run
```

#### env requirement create

Append required names, skipping duplicates

`gregale env requirement create [--dry-run] [--from-env-file <PATH>] [<KEY>...]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview added names without writing |  |
| `--from-env-file <PATH>` | merge key names from a local dotenv file; excludes positional names, never stores values |  |

Examples:

```sh
gregale env requirement create REDIS_URL --dry-run
gregale env requirement create --from-env-file .env.example --dry-run
```

#### env requirement delete

Remove declared names; unknown names fail without changes

`gregale env requirement delete [--dry-run] <KEY>...`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview removed names and explicit-empty outcome without writing |  |

Examples:

```sh
gregale env requirement delete OLD_API_KEY --dry-run
```

#### env requirement get

Show required names, declaration status, and source path

`gregale env requirement get`

#### env requirement clear

Remove the local declaration of required names

`gregale env requirement clear`

Without one, completeness is unknown.

### env pull

Pull sealed-secret keys to a .env skeleton (values blank)

`gregale env pull [--dry-run] [--app <slug>] [--env <SCOPE>] [-o <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview missing key skeletons and preserved local keys without writing files |  |
| `--app <slug>` | app slug (defaults to linked context) |  |
| `--env <SCOPE>` | env scope (defaults to linked project environment) (also --scope) |  |
| `-o <PATH>` | output file (default .env) |  |

Examples:

```sh
gregale env pull --app my-api
gregale env pull --app my-api --env staging
gregale env pull --app my-api --dry-run --json
```

### env push

Push KEY=VALUE pairs as sealed secrets or plain variables

`gregale env push [--wait-for-ack] [--timeout <DURATION>] [--dry-run] [--app <slug>] [--env <SCOPE>] [-f <PATH>] [--from-stdin] [--restart] [--secret-scan <MODE>] [--no-guard] [--plain]`

| Flag | Meaning | |
|---|---|---|
| `--wait-for-ack` | wait for application acknowledgements for uploaded keys |  |
| `--timeout <DURATION>` | restart and acknowledgement wait limit after uploading (default 2m; requires --wait-for-ack) |  |
| `--dry-run` | preview key changes, scan findings, and quota without uploading or restarting |  |
| `--app <slug>` | app slug (defaults to linked context) |  |
| `--env <SCOPE>` | env scope (defaults to linked project environment) (also --scope) |  |
| `-f <PATH>` | input file (default .env) |  |
| `--from-stdin` | read KEY=VALUE pairs from stdin |  |
| `--restart` | restart app after applying changes (otherwise changes apply on next cold wake) |  |
| `--secret-scan <MODE>` | note pairs that look like credentials (all values are sealed) | one of `on` · `off` · `strict` · `source-tree` |
| `--no-guard` | do not open a config guard for these changes |  |
| `--plain` | store the pairs as readable, non-secret variables; refuses values that look like credentials |  |

Examples:

```sh
gregale env push --app my-api --dry-run
printf 'LOG_LEVEL=info\n' | gregale env push --app my-api --from-stdin --plain
gregale env push --app my-api --restart
```

Use --restart to apply them now.

With --plain the pairs stay readable; a value that looks like a credential stops the push.

### env import

Import sealed secrets from Doppler, 1Password, AWS or Vault

`gregale env import [--app <slug>] [--env <SCOPE>] [--project-env <PROJECT/ENV>] [--secret-group <NAME>] [--org <ORG>] [--overwrite] [--only <KEYS>] [--prefix <PREFIX>] [--skip-invalid] [--key <NAME>] [--restart] [--dry-run] <source>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked context) |  |
| `--env <SCOPE>` | env scope (defaults to linked project environment) (also --scope) |  |
| `--project-env <PROJECT/ENV>` | import into a project environment |  |
| `--secret-group <NAME>` | import into an existing secret group |  |
| `--org <ORG>` | organization that owns the secret group |  |
| `--overwrite` | replace keys that already exist (old value stays in history) |  |
| `--only <KEYS>` | import just these comma-separated keys (after --prefix) |  |
| `--prefix <PREFIX>` | prepend this to every imported key |  |
| `--skip-invalid` | skip source keys that are not valid Gregale keys |  |
| `--key <NAME>` | store a whole AWS secret string under this key |  |
| `--restart` | restart the app, or the group&#39;s linked apps, after importing |  |
| `--dry-run` | show what would be created, skipped or overwritten |  |

Examples:

```sh
gregale env import doppler:shop/prd --app my-api --dry-run
gregale env import op://Production/stripe --secret-group stripe-live
gregale env import aws-sm:prod/my-api --app my-api --env production --restart
gregale env import vault:secret/shop --project-env shop/staging
```

Runs the provider&#39;s own CLI with your login; Gregale never stores provider credentials.

Existing keys are skipped unless --overwrite; --dry-run shows the plan without writing.

### env diff

Render the env-diff matrix (presence / value-equality across scopes)

`gregale env diff [--app <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked context) |  |

Examples:

```sh
gregale env diff --app my-api
gregale env diff --app my-api --json
```

### env history

List env and secret revisions and the config guard&#39;s verdicts

`gregale env history [--app <slug>] [--env <SCOPE>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked context) |  |
| `--env <SCOPE>` | env scope (defaults to linked project environment) (also --scope) |  |
| `--limit <N>` | revisions to show (1-100, default 20) |  |

Examples:

```sh
gregale env history --app my-api
gregale env history --app my-api --env staging --json
```

### env rollback

Restore a scope&#39;s variables to a config revision

`gregale env rollback [--app <slug>] [--env <SCOPE>] [--yes] [--no-guard] <revision>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked context) |  |
| `--env <SCOPE>` | env scope (defaults to linked project environment) (also --scope) |  |
| `--yes` | skip the typed confirmation |  |
| `--no-guard` | do not open a config guard for the rollback |  |

Examples:

```sh
gregale env rollback 12 --app my-api
gregale env rollback 12 --app my-api --yes
```

Applied as one guarded change. Secrets come back from sealed history (kept 30 days, 10 values per key); one no longer kept is listed, not restored.

### env exec

Run a local command with a non-production environment

`gregale env exec [--app <slug>] [--env <NAME>] [--scope <NAME>] [--mfa-code <CODE>] <command> [arg...]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked context) |  |
| `--env <NAME>` | environment (defaults to linked project environment) |  |
| `--scope <NAME>` | alias for --env |  |
| `--mfa-code <CODE>` | current authenticator code (asked for in a terminal) |  |

Examples:

```sh
gregale env exec --env development -- npm run dev
gregale env exec --app api --env staging -- python manage.py shell
```

Sealed values are opened and merged over your shell&#39;s environment for the command only; nothing is written to disk.

Production and protected environments are refused. Needs an owner or admin and a current authenticator code, asked for in a terminal.

Each open is recorded in the account&#39;s security log; 30 opens per person per hour.


## secret-group

Share sealed values across projects and apps

`gregale secret-group [<subcommand>]`

### secret-group version

Destroy a key&#39;s retained earlier values and keep its current value

#### secret-group version purge

Destroy a key&#39;s retained earlier values and keep its current value

`gregale secret-group version purge [--yes] [--org <ORG>] <name> <KEY>...`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm without prompting |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

Examples:

```sh
gregale secret-group version purge stripe-live STRIPE_KEY --yes
```

### secret-group list

List secret groups

`gregale secret-group list [--org <ORG>]`

| Flag | Meaning | |
|---|---|---|
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

### secret-group create

Create an empty secret group

`gregale secret-group create [--org <ORG>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

Examples:

```sh
gregale secret-group create stripe-live
```

### secret-group get

Show a group&#39;s keys and links

`gregale secret-group get [--org <ORG>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

### secret-group delete

Delete a group and its values

`gregale secret-group delete [--unlink] [--yes] [--org <ORG>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--unlink` | remove every link first |  |
| `--yes` | confirm without prompting |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

### secret-group set

Set keys of a group

`gregale secret-group set [--from-stdin] [--file <PATH>] [--restart] [--rotate-every <INTERVAL>] [--org <ORG>] <name> [KEY=VALUE...]`

| Flag | Meaning | |
|---|---|---|
| `--from-stdin` | read KEY=VALUE pairs from stdin |  |
| `--file <PATH>` | read KEY=VALUE pairs from a private file |  |
| `--restart` | restart linked apps still running an older value |  |
| `--rotate-every <INTERVAL>` | also set a rotation policy for each key, such as 90d |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

Examples:

```sh
printf 'STRIPE_KEY=%s\n' "$KEY" | gregale secret-group set stripe-live --from-stdin
```

### secret-group rotate

Replace values of existing keys

`gregale secret-group rotate [--from-stdin] [--file <PATH>] [--restart] [--undo] [--rotate-every <INTERVAL>] [--org <ORG>] <name> [KEY=VALUE...]`

| Flag | Meaning | |
|---|---|---|
| `--from-stdin` | read KEY=VALUE pairs from stdin |  |
| `--file <PATH>` | read KEY=VALUE pairs from a private file |  |
| `--restart` | restart linked apps still running an older value |  |
| `--undo` | restore each named key&#39;s previous value instead of setting a new one |  |
| `--rotate-every <INTERVAL>` | also set a rotation policy for each key, such as 90d (not with --undo) |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

Examples:

```sh
printf 'STRIPE_KEY=%s\n' "$KEY" | gregale secret-group rotate stripe-live --from-stdin --restart
gregale secret-group rotate stripe-live --undo STRIPE_KEY --restart
```

### secret-group history

List a key&#39;s retained earlier values (metadata only)

`gregale secret-group history [--org <ORG>] <name> <KEY>`

| Flag | Meaning | |
|---|---|---|
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

Examples:

```sh
gregale secret-group history stripe-live STRIPE_KEY
```

### secret-group unset

Remove keys from a group

`gregale secret-group unset [--purge-history] [--org <ORG>] <name> <KEY>...`

| Flag | Meaning | |
|---|---|---|
| `--purge-history` | also destroy retained earlier values, so rotate --undo cannot bring them back |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

### secret-group link

Link a group to a project environment or an app scope

`gregale secret-group link [--project <PROJECT>] [--app <APP>] [--env <ENV>] [--org <ORG>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <PROJECT>` | project whose environment receives the keys |  |
| `--app <APP>` | app that receives the keys |  |
| `--env <ENV>` | project environment with --project; deployment scope with --app (default: default) |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |

Examples:

```sh
gregale secret-group link stripe-live --project shop --env production
gregale secret-group link sentry --app api
```

### secret-group unlink

Remove one link of a group

`gregale secret-group unlink [--project <PROJECT>] [--app <APP>] [--env <ENV>] [--org <ORG>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <PROJECT>` | project whose environment receives the keys |  |
| `--app <APP>` | app that receives the keys |  |
| `--env <ENV>` | project environment with --project; deployment scope with --app (default: default) |  |
| `--org <ORG>` | organization that owns the group (default: your personal account) |  |


## domain

Manage custom domains

`gregale domain [<subcommand>]`

### domain default

Set a verified domain as the app default

#### domain default set

Set a verified domain as the app default

`gregale domain default set <domain>`

### domain plan

Review declared domain bindings without changing them

`gregale domain plan --file <PATH> [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--file <PATH>` | domain manifest YAML or JSON | required |
| `--out <PATH>` | save a new reviewed JSON plan |  |

### domain apply

Atomically apply a reviewed domain plan

`gregale domain apply --plan <PATH> [--confirm] [--rollback-out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | reviewed plan JSON | required |
| `--confirm` | confirm every reviewed binding change |  |
| `--rollback-out <PATH>` | save previous bindings as a new manifest |  |

### domain move

Move a verified domain to a serving app or environment

`gregale domain move --app <SLUG> [--env <ENV>] [--dry-run] [--confirm] [--rollback-out <PATH>] <domain>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | destination app slug | required |
| `--env <ENV>` | destination environment; omitted selects default routing (also --environment) |  |
| `--dry-run` | review without applying |  |
| `--confirm` | confirm the move |  |
| `--rollback-out <PATH>` | save previous binding as a new manifest |  |

Keeps TXT proof, certificate state and wildcard issuance budgets. Use --dry-run to review or --confirm to commit.

### domain setup

Guide DNS setup and wait for verification and TLS

`gregale domain setup --app <SLUG> [--env <SLUG>] [--timeout <DURATION>] [--poll-interval <DURATION>] <domain>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app to attach to | required |
| `--env <SLUG>` | project environment to route to (also --environment) |  |
| `--timeout <DURATION>` | verification wait deadline (default 10m, maximum 1h) |  |
| `--poll-interval <DURATION>` | verification interval (5s..1m, default 10s) |  |

Examples:

```sh
gregale domain setup api.example.com --app my-api
```

Offers a default-domain change at the end.

### domain list

List custom domain bindings

`gregale domain list [--app <SLUG>] [--selector|-l <SELECTOR>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | only this app&#39;s domains |  |
| `--selector|-l <SELECTOR>` | only domains of apps whose labels match (preview) |  |

### domain create

Bind a custom domain to an app or project environment

`gregale domain create [--domain <DOMAIN>] --app <SLUG> [--env <SLUG>] [<domain>]`

| Flag | Meaning | |
|---|---|---|
| `--domain <DOMAIN>` | domain to attach (or the first argument) |  |
| `--app <SLUG>` | app slug to attach to | required |
| `--env <SLUG>` | project environment to route this domain to (also --environment) |  |

### domain delete

Remove a custom domain binding

`gregale domain delete [--yes] [--app <SLUG>] <domain>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm removal without prompting |  |
| `--app <SLUG>` | refuse unless the domain is bound to this app |  |

### domain verify

Check DNS and certificate verification status

`gregale domain verify [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] <domain>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | wait for verified ownership, correct routing, and HTTPS |  |
| `--timeout <DURATION>` | maximum wait (default 10m, maximum 1h) |  |
| `--poll-interval <DURATION>` | check interval (5s..1m, default 5s) |  |

Exits nonzero while pending.

Checks ownership and routing immediately; --wait waits for HTTPS readiness.

### domain get

Show a domain&#39;s cert details

`gregale domain get <domain>`

### domain status

Show TLS status for all domains, or one domain&#39;s conditions

`gregale domain status [<domain>]`

Examples:

```sh
gregale domain status
gregale domain status shop.example.com
```

With a domain, prints its Ready, Verified and CertificateReady conditions (preview).

### domain host

Choose which names below a wildcard domain get certificates

With an allowlist, the edge refuses certificates for every other name, so random names cannot use up the wildcard&#39;s issuance budget. Routing is unchanged.

#### domain host set

Allow only these names (replaces the list)

`gregale domain host set <*.domain> <name>...`

Examples:

```sh
gregale domain host set '*.example.com' app api eu.shop
```

#### domain host get

Show the allowlist

`gregale domain host get <*.domain>`

#### domain host clear

Remove the allowlist so every name may get a certificate

`gregale domain host clear <*.domain>`


## edge

Manage edge rules, rule lists, caching and CORS

`gregale edge [<subcommand>]`

### edge rule

Route, rewrite, protect or rate-limit an app&#39;s requests at the edge

`gregale edge rule [waf|attack-mode|recipe|emergency|list|summary|trace|create|get|update|delete|history|recipes|suggest|stats|review|events|rollback] [--app <slug>] [--kind <value>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (for subcommands that take one) |  |
| `--kind <value>` | rule kind | one of `route` · `rewrite` · `redirect` · `headers` · `cors` · `jwt` · `ip` · `validate` · `limit` · `geo` · `maintenance` · `throttle` · `budget` · `cache` · `respond` · `retry` · `circuit_breaker` · `waf` · `async` · `challenge` |

#### edge rule waf

review · update

`gregale edge rule waf <review|update>`

##### edge rule waf review

Group WAF detections by rule and path to find false positives

`gregale edge rule waf review [--app <slug>] [--rule <ID>] [--since <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--rule <ID>` | only this kind=waf rule id, or a Gregale emergency rule (GM-NNNN) |  |
| `--since <DURATION>` | how far back, e.g. 24h or 7d (default 7d, clamped to the plan window) |  |

Examples:

```sh
gregale edge rule waf review --app my-api
gregale edge rule waf review --app my-api --rule RULE_ID --since 24h
```

Each group is assessed: likely_false_positive (a documented false positive sent as real users send it: 3+ clients on 3+ networks over 2h+, none sending most, most tripping no other signature), likely_attack (clients flagged on many paths), excluded or review (read the examples; a path flagged from many clients looks like a false positive but also like a few addresses probing it).

Detections are sampled, so counts are lower bounds.

##### edge rule waf update

Add or remove CRS rule IDs on a kind=waf rule&#39;s exclusions

`gregale edge rule waf update [--add <IDS>] [--remove <IDS>] <rule-id>`

| Flag | Meaning | |
|---|---|---|
| `--add <IDS>` | CRS rule IDs to exclude, comma-separated |  |
| `--remove <IDS>` | CRS rule IDs to stop excluding, comma-separated |  |

Examples:

```sh
gregale edge rule waf update RULE_ID --add 942190
gregale edge rule waf update RULE_ID --remove 942100
```

Keeps the rest of the rule&#39;s WAF action and its penalty.

#### edge rule attack-mode

Switch attack mode on, off, or show it

`gregale edge rule attack-mode [set|get] [--app <slug>] [--for <DURATION>] [on|off|status]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--for <DURATION>` | with on: how long attack mode stays on (default 1h, 15m to 24h) |  |

Examples:

```sh
gregale edge rule attack-mode set on --app my-api --for 1h
gregale edge rule attack-mode set --app my-api
gregale edge rule attack-mode set off --app my-api
```

Attack mode challenges every visitor to the app for a while (15m to 24h); clients that are not browsers need a verified API key or JWT.

##### edge rule attack-mode set

Switch attack mode on, off, or show it

`gregale edge rule attack-mode set [--app <slug>] [--for <DURATION>] [on|off|status]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--for <DURATION>` | with on: how long attack mode stays on (default 1h, 15m to 24h) |  |

Examples:

```sh
gregale edge rule attack-mode set on --app my-api --for 1h
gregale edge rule attack-mode set --app my-api
gregale edge rule attack-mode set off --app my-api
```

Attack mode challenges every visitor to the app for a while (15m to 24h); clients that are not browsers need a verified API key or JWT.

##### edge rule attack-mode get

Switch attack mode on, off, or show it

`gregale edge rule attack-mode get [--app <slug>] [--for <DURATION>] [on|off|status]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--for <DURATION>` | with on: how long attack mode stays on (default 1h, 15m to 24h) |  |

Examples:

```sh
gregale edge rule attack-mode set on --app my-api --for 1h
gregale edge rule attack-mode set --app my-api
gregale edge rule attack-mode set off --app my-api
```

Attack mode challenges every visitor to the app for a while (15m to 24h); clients that are not browsers need a verified API key or JWT.

#### edge rule recipe

Add a protection recipe&#39;s rule to an app in log mode

`gregale edge rule recipe [apply] [--app <slug>] [--host <HOST>] [--set <NAME=VALUE>] [--enforce] [--alert-webhook-url <URL>] [--alert-webhook-secret-stdin] [--alert-webhook-secret <VALUE>] [--alert-threshold <N>] <recipe>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--host <HOST>` | restrict the rule to one hostname (default: every host the app serves) |  |
| `--set <NAME=VALUE>` | recipe parameter name=value (repeat) |  |
| `--enforce` | enforce immediately instead of starting in log mode |  |
| `--alert-webhook-url <URL>` | also alert this webhook when the rule spikes |  |
| `--alert-webhook-secret-stdin` | read the spike alert&#39;s webhook signing secret from stdin |  |
| `--alert-webhook-secret <VALUE>` | spike alert webhook signing secret (prefer --alert-webhook-secret-stdin) |  |
| `--alert-threshold <N>` | spike alert threshold in matches per hour (default 100) |  |

Examples:

```sh
gregale edge rule recipe apply block-unverified-bots --app my-api
gregale edge rule recipe apply allow-ips-only --app my-api --set cidrs=203.0.113.7,198.51.100.0/24
```

Use --enforce to enforce it immediately.

##### edge rule recipe apply

Add a protection recipe&#39;s rule to an app in log mode

`gregale edge rule recipe apply [--app <slug>] [--host <HOST>] [--set <NAME=VALUE>] [--enforce] [--alert-webhook-url <URL>] [--alert-webhook-secret-stdin] [--alert-webhook-secret <VALUE>] [--alert-threshold <N>] <recipe>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--host <HOST>` | restrict the rule to one hostname (default: every host the app serves) |  |
| `--set <NAME=VALUE>` | recipe parameter name=value (repeat) |  |
| `--enforce` | enforce immediately instead of starting in log mode |  |
| `--alert-webhook-url <URL>` | also alert this webhook when the rule spikes |  |
| `--alert-webhook-secret-stdin` | read the spike alert&#39;s webhook signing secret from stdin |  |
| `--alert-webhook-secret <VALUE>` | spike alert webhook signing secret (prefer --alert-webhook-secret-stdin) |  |
| `--alert-threshold <N>` | spike alert threshold in matches per hour (default 100) |  |

Examples:

```sh
gregale edge rule recipe apply block-unverified-bots --app my-api
gregale edge rule recipe apply allow-ips-only --app my-api --set cidrs=203.0.113.7,198.51.100.0/24
```

Use --enforce to enforce it immediately.

#### edge rule emergency

list · disable · enable

`gregale edge rule emergency <list|disable|enable>`

##### edge rule emergency list

List the Gregale WAF emergency rules that check the app&#39;s requests

`gregale edge rule emergency list [--app <slug>] [--window <WINDOW>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--window <WINDOW>` | count matches over 1h, 24h or 7d (default 24h) |  |

Examples:

```sh
gregale edge rule emergency list --app my-api
gregale edge rule emergency list --app my-api --window 7d
```

Gregale emergency rules are virtual patches for newly published exploits, checked for every app on every plan before its own rules. observe records matches; block answers 403.

Their matches appear in edge rule events as &#34;Gregale emergency rule GM-NNNN&#34;.

OBSERVED and BLOCKED count each rule&#39;s matches on the app&#39;s requests over --window; `gregale edge rule waf review --rule GM-NNNN` shows example requests.

##### edge rule emergency disable

Stop one Gregale WAF emergency rule checking the app&#39;s requests

`gregale edge rule emergency disable [--app <slug>] <GM-NNNN>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |

Examples:

```sh
gregale edge rule emergency disable GM-0001 --app my-api
```

##### edge rule emergency enable

Let an excluded WAF emergency rule check the app&#39;s requests again

`gregale edge rule emergency enable [--app <slug>] <GM-NNNN>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |

Examples:

```sh
gregale edge rule emergency enable GM-0001 --app my-api
```

#### edge rule list

List edge rules

`gregale edge rule list [--app <slug>] [--kind <value>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | filter to a single app slug |  |
| `--kind <value>` | filter to a single kind | one of `route` · `rewrite` · `redirect` · `headers` · `cors` · `jwt` · `ip` · `validate` · `limit` · `geo` · `maintenance` · `throttle` · `budget` · `cache` · `respond` · `retry` · `circuit_breaker` · `waf` · `async` · `challenge` |

#### edge rule summary

Show what the edge rejected for an app

`gregale edge rule summary --app <slug> [--range <WINDOW>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--range <WINDOW>` | time window (default 1h) | one of `5m` · `15m` · `1h` · `6h` · `24h` · `7d` · `15d` |

Includes pre-auth blocks, validation failures and gate rejections by status.

#### edge rule trace

Simulate composed edge-rule outcomes and request policies

`gregale edge rule trace [--config <file|->] [--app <slug>] [--url <URL>] [--path </path>] [--method <method>] [--client-ip <IP>] [--country <CC>] [--asn <AS>] [--verified-bot] [--verified-ai-crawler] [--header <Name:Value>] [--body-file <path|->] [--proposal <file|->] [--add-rule <JSON|@FILE>] [--remove-rule <ID>]`

| Flag | Meaning | |
|---|---|---|
| `--config <file|->` | load a versioned JSON scenario (headers array; body or body_base64); - reads stdin and is exclusive with request flags |  |
| `--app <slug>` | app slug (required unless --config is used) |  |
| `--url <URL>` | absolute HTTP(S) request URL (required unless --config or --path is used) |  |
| `--path </path>` | request path (and query) on the app&#39;s own URL, instead of --url |  |
| `--method <method>` | request method (default GET) |  |
| `--client-ip <IP>` | simulated client IP for kind=ip rules |  |
| `--country <CC>` | simulated ISO alpha-2 country for kind=geo rules |  |
| `--asn <AS>` | simulated client autonomous system for asn conditions (e.g. AS13335) |  |
| `--verified-bot` | simulate a client IP that passes crawler verification (verified_bot = the crawler the User-Agent claims) |  |
| `--verified-ai-crawler` | simulate a client IP inside the published ranges of the AI crawler the User-Agent claims (verified_ai_crawler) |  |
| `--header <Name:Value>` | simulated request header; repeat for multiple values |  |
| `--body-file <path|->` | request body file or - for stdin (max 1 MiB; contents are withheld) |  |
| `--proposal <file|->` | compare against a proposed change: JSON {add,update,remove} file or - for stdin |  |
| `--add-rule <JSON|@FILE>` | compare against adding this rule (create-request JSON or @file; repeat) |  |
| `--remove-rule <ID>` | compare against removing this rule id (repeat) |  |

Examples:

```sh
gregale edge rule trace --app my-api --url https://api.example.com/admin --add-rule '{"kind":"maintenance","match_host":"api.example.com","match_path":"/admin/*","action":{"maintenance":{"message":"migrating"}}}'
```

Covers budget, throttle, retry, circuit-breaker and async-route policy. --config loads reusable JSON scenarios; see the edge-rule-trace docs.

#### edge rule create

Add an edge rule

`gregale edge rule create --app <slug> --kind <KIND> --match-host <HOST> [--match-path <PATH>] [--match-method <METHOD>] [--match-header <Name=Value>] [--priority <N>] [--enabled[=true|false]] [--throttle-requests-per-second <RPS>] [--throttle-burst <N>] [--throttle-key-by <KEY>] [--redirect-status <CODE>] [--redirect-to <URL>] [--template] [--rewrite-from <PATH>] [--rewrite-to <PATH>] [--route-target-slug <slug>] [--cache-max-age-seconds <N>] [--cache-stale-while-revalidate-seconds <N>] [--budget-ms <MS>] [--retry-max-attempts <N>] [--circuit-failure-threshold <RATIO>] [--circuit-open-seconds <N>] [--respond-status <CODE>] [--respond-body <JSON>] [--ip-allow <CIDR>] [--ip-deny <CIDR>] [--geo-allow <CC>] [--geo-deny <CC>] [--jwt-issuer <ISSUER>] [--jwt-jwks-url <URL>] [--on-success-webhook <ID>] [--on-failure-webhook <ID>] [--async-max-attempts <N>] [--async-retry-base-seconds <N>] [--async-retry-max-seconds <N>] [--async-retry-jitter-seconds <N>] [--async-max-age-seconds <N>] [--waf-mode <MODE>] [--waf-paranoia-level <N>] [--waf-anomaly-threshold <N>] [--waf-exclude-rules <IDS>] [--waf-inspect-body-bytes <BYTES>] [--waf-graphql-paths <PATHS>] [--challenge-difficulty <BITS>] [--challenge-pass-ttl <SECONDS>] [--challenge-max-difficulty <BITS>] [--validate-schema <JSON|@FILE|->] [--validate-mode <MODE>] [--validate-content-type <TYPE>] [--validate-max-body-bytes <N>] [--validate-apply-while-streaming] [--validate-reject-unknown-fields] [--validate-path-template <TEMPLATE>] [--validate-path-schema <JSON|@FILE|->] [--validate-query-schema <JSON|@FILE|->] [--validate-headers-schema <JSON|@FILE|->] [--cors-allow-credentials] [--cors-max-age-seconds <SECONDS>] [--jwt-platform-tenant-external-ref-claim <CLAIM>] [--jwt-platform-tenant-unresolved <reject|pass>] [--limit-max-body-bytes <BYTES>] [--limit-max-body-bytes-streaming <BYTES>] [--throttle-jwt-claim <CLAIM>] [--throttle-max-keys-per-rule <N>] [--throttle-missing-key-policy <POLICY>] [--throttle-key-field <FIELD>] [--throttle-count-status <CODE>] [--cache-stale-if-error-seconds <SECONDS>] [--cache-refresh-only-when-awake] [--total-deadline-ms <MS>] [--budget-allow-override-header <HEADER>] [--retry-allow-non-idempotent] [--retry-min-remaining-ms <MS>] [--retry-backoff-ms <MS>] [--retry-budget-percent <PERCENT>] [--retry-budget-min-retries <N>] [--circuit-min-requests <N>] [--circuit-window-seconds <SECONDS>] [--circuit-max-open-seconds <SECONDS>] [--maintenance-retry-after-seconds <SECONDS>] [--maintenance-message <TEXT>] [--match <JSON|@FILE|->] [--mode <MODE>] [--penalty-for <DURATION>] [--penalty-after <N>] [--penalty-within <DURATION>] [--cache-methods <METHOD>]... [--cache-vary-on <HEADER>]... [--cors-allow-header <HEADER>]... [--cors-allow-method <METHOD>]... [--cors-allow-origin <ORIGIN>]... [--cors-expose-header <HEADER>]... [--description <TEXT>] [--expires-at <RFC3339>] [--expires-in <DURATION>] [--headers-request-add <NAME:VALUE>]... [--headers-request-remove <NAME>]... [--headers-request-set <NAME:VALUE>]... [--headers-response-add <NAME:VALUE>]... [--headers-response-remove <NAME>]... [--headers-response-set <NAME:VALUE>]... [--jwt-algorithm <ALG>]... [--jwt-audience <AUDIENCE>]... [--jwt-require-exp] [--jwt-required-claim <NAME=VALUE>]... [--name <NAME>] [--redirect-header <NAME:VALUE>]...`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--kind <KIND>` | rule kind | required; one of `route` · `rewrite` · `redirect` · `headers` · `cors` · `jwt` · `ip` · `validate` · `limit` · `geo` · `maintenance` · `throttle` · `budget` · `cache` · `respond` · `retry` · `circuit_breaker` · `waf` · `async` · `challenge` |
| `--match-host <HOST>` | host to match; @app covers every host the app serves | required |
| `--match-path <PATH>` | path glob to match (default / covers only the root, except /** for waf and challenge; /** covers every path) |  |
| `--match-method <METHOD>` | HTTP method to match (repeat for multiple) |  |
| `--match-header <Name=Value>` | exact request header selector (repeat) |  |
| `--priority <N>` | match priority; lower wins (default 100) |  |
| `--enabled[=true|false]` | whether the rule is enabled (default true) | one of `true` · `false` |
| `--throttle-requests-per-second <RPS>` | kind=throttle: refill rate in requests per second |  |
| `--throttle-burst <N>` | kind=throttle: token-bucket burst |  |
| `--throttle-key-by <KEY>` | kind=throttle: bucket key (none\|api_key\|consumer_id\|jwt_subject\|jwt_claim\|country\|ip\|composite) |  |
| `--redirect-status <CODE>` | kind=redirect: 301\|302\|307\|308 |  |
| `--redirect-to <URL>` | kind=redirect: Location URL |  |
| `--template` | kind=redirect\|headers: expand ${name} request values (host, path, query, client_ip, country, asn, header:&lt;name&gt;, …) |  |
| `--rewrite-from <PATH>` | kind=rewrite: from path |  |
| `--rewrite-to <PATH>` | kind=rewrite: to path |  |
| `--route-target-slug <slug>` | kind=route: target app slug |  |
| `--cache-max-age-seconds <N>` | kind=cache: fresh window (default 60; max 3600) |  |
| `--cache-stale-while-revalidate-seconds <N>` | kind=cache: serve stale during a background refresh (max 300) |  |
| `--budget-ms <MS>` | kind=budget: execution budget in ms (at most the plan ceiling: 30 s Free, 60 s Hobby, 5 min Pro, 15 min Scale) |  |
| `--retry-max-attempts <N>` | kind=retry: total attempts including the original (default 2; max 3) |  |
| `--circuit-failure-threshold <RATIO>` | kind=circuit_breaker: failure ratio that opens the app&#39;s instance-health breaker (default 0.5); the highest-priority rule tunes every instance, selectors do not partition it |  |
| `--circuit-open-seconds <N>` | kind=circuit_breaker: first open interval (default 5) |  |
| `--respond-status <CODE>` | kind=respond (preview apps only): response status (default 200) |  |
| `--respond-body <JSON>` | kind=respond: JSON response body (max 64 KiB) |  |
| `--ip-allow <CIDR>` | kind=ip: allow CIDR (repeat) |  |
| `--ip-deny <CIDR>` | kind=ip: deny CIDR (repeat) |  |
| `--geo-allow <CC>` | kind=geo: allow ISO country code (repeat) |  |
| `--geo-deny <CC>` | kind=geo: deny ISO country code (repeat) |  |
| `--jwt-issuer <ISSUER>` | kind=jwt: token issuer |  |
| `--jwt-jwks-url <URL>` | kind=jwt: JWKS URL (https) |  |
| `--on-success-webhook <ID>` | success webhook subscription; repeat when updating async policy |  |
| `--on-failure-webhook <ID>` | failure webhook subscription; repeat when updating async policy |  |
| `--async-max-attempts <N>` | total attempts (0 = plan default; capped by plan) |  |
| `--async-retry-base-seconds <N>` | exponential retry base delay |  |
| `--async-retry-max-seconds <N>` | maximum exponential retry delay |  |
| `--async-retry-jitter-seconds <N>` | retry jitter fraction (0..1) |  |
| `--async-max-age-seconds <N>` | invocation lifetime from acceptance (0 = plan default; capped by plan) |  |
| `--waf-mode <MODE>` | kind=waf: observe (default), warn, or block; warn and block check headers and URL in-path at paranoia level 1 | one of `observe` · `warn` · `block` |
| `--waf-paranoia-level <N>` | kind=waf: OWASP CRS paranoia level 1 or 2 (default 1) |  |
| `--waf-anomaly-threshold <N>` | kind=waf: anomaly score that counts as a detection, 1..100 (default 5) |  |
| `--waf-exclude-rules <IDS>` | kind=waf: comma-separated CRS rule IDs left out of scoring |  |
| `--waf-inspect-body-bytes <BYTES>` | kind=waf: request body bytes to inspect, 1..65536 (default 8192) |  |
| `--waf-graphql-paths <PATHS>` | kind=waf: comma-separated GraphQL endpoint paths besides /graphql and /api/graphql |  |
| `--challenge-difficulty <BITS>` | kind=challenge: proof-of-work difficulty in leading zero bits, 10..22 (default 16) |  |
| `--challenge-pass-ttl <SECONDS>` | kind=challenge: seconds a solved challenge lets the browser through, 300..86400 (default 3600) |  |
| `--challenge-max-difficulty <BITS>` | kind=challenge: raise the difficulty up to this many bits, at most 22, while the rule serves far more challenge pages than usual (default: fixed) |  |
| `--validate-schema <JSON|@FILE|->` | JSON Schema (inline JSON, @file, or - for stdin; max 64 KiB) |  |
| `--validate-mode <MODE>` | invalid-request behavior (default block) | one of `block` · `observe` · `warn` |
| `--validate-content-type <TYPE>` | accepted application media type (repeat; e.g. application/json) |  |
| `--validate-max-body-bytes <N>` | optional body cap in bytes (0 = 25 MiB or the plan cap, whichever is lower) |  |
| `--validate-apply-while-streaming` | also validate streaming requests |  |
| `--validate-reject-unknown-fields` | reject fields not declared by the schema |  |
| `--validate-path-template <TEMPLATE>` | OpenAPI path template for the path schema (match-path must use ?* for each placeholder) |  |
| `--validate-path-schema <JSON|@FILE|->` | object JSON Schema for path parameters (inline JSON, @file, or -) |  |
| `--validate-query-schema <JSON|@FILE|->` | object JSON Schema for query parameters (inline JSON, @file, or -) |  |
| `--validate-headers-schema <JSON|@FILE|->` | object JSON Schema for request headers, lowercase names (inline JSON, @file, or -) |  |
| `--cors-allow-credentials` | kind=cors: allow credentials |  |
| `--cors-max-age-seconds <SECONDS>` | kind=cors: preflight max age |  |
| `--jwt-platform-tenant-external-ref-claim <CLAIM>` | kind=jwt: claim containing the platform tenant external reference |  |
| `--jwt-platform-tenant-unresolved <reject|pass>` | kind=jwt: reject (default) or pass a verified token whose customer claim names no tenant |  |
| `--limit-max-body-bytes <BYTES>` | kind=limit: buffered body cap (required; 1..25 MiB) |  |
| `--limit-max-body-bytes-streaming <BYTES>` | kind=limit: streaming body cap (0 inherits buffered cap) |  |
| `--throttle-jwt-claim <CLAIM>` | kind=throttle: JWT claim when key-by is jwt_claim |  |
| `--throttle-max-keys-per-rule <N>` | kind=throttle: maximum distinct consumer buckets |  |
| `--throttle-missing-key-policy <POLICY>` | kind=throttle: behavior when identity is missing | one of `shared` · `reject` |
| `--throttle-key-field <FIELD>` | kind=throttle: composite key field (ip\|country\|api_key\|consumer_id\|jwt_subject\|jwt_claim\|method\|path\|header:&lt;name&gt;; repeat) |  |
| `--throttle-count-status <CODE>` | kind=throttle: charge the bucket only for responses with this status (repeat) |  |
| `--cache-stale-if-error-seconds <SECONDS>` | kind=cache: serve stale on origin failure (default 300; 0 disables; max 300) |  |
| `--cache-refresh-only-when-awake` | kind=cache: refresh only on a running instance. Requires stale-while-revalidate and stale-if-error 0 |  |
| `--total-deadline-ms <MS>` | kind=budget: total deadline from public ingress, including upload, wake and queue |  |
| `--budget-allow-override-header <HEADER>` | kind=budget: header allowed to override the budget |  |
| `--retry-allow-non-idempotent` | kind=retry: allow POST/PATCH replay when Idempotency-Key is honored |  |
| `--retry-min-remaining-ms <MS>` | kind=retry: remaining request budget required before replay |  |
| `--retry-backoff-ms <MS>` | kind=retry: delay before replay |  |
| `--retry-budget-percent <PERCENT>` | kind=retry: retry budget as percent of originals |  |
| `--retry-budget-min-retries <N>` | kind=retry: minimum retries allowed per window |  |
| `--circuit-min-requests <N>` | kind=circuit_breaker: observations before consulting the failure ratio |  |
| `--circuit-window-seconds <SECONDS>` | kind=circuit_breaker: rolling failure window |  |
| `--circuit-max-open-seconds <SECONDS>` | kind=circuit_breaker: maximum open interval |  |
| `--maintenance-retry-after-seconds <SECONDS>` | kind=maintenance: Retry-After hint |  |
| `--maintenance-message <TEXT>` | kind=maintenance: operator message |  |
| `--match <JSON|@FILE|->` | match condition ANDed with the selectors (JSON, @file, or -) |  |
| `--mode <MODE>` | enforce (default) or log: a log-mode rule only counts matches | one of `enforce` · `log` |
| `--penalty-for <DURATION>` | kind=ip\|geo\|throttle\|waf (block): block a client this rule keeps refusing from the whole app for this long (1m to 24h) |  |
| `--penalty-after <N>` | with --penalty-for: refusals that box the client (default 1) |  |
| `--penalty-within <DURATION>` | with --penalty-for: window the refusals count in (default 1m) |  |
| `--cache-methods <METHOD>` | kind=cache: cacheable method (repeatable) |  |
| `--cache-vary-on <HEADER>` | kind=cache: header to vary on (repeatable) |  |
| `--cors-allow-header <HEADER>` | kind=cors: allowed header (repeatable) |  |
| `--cors-allow-method <METHOD>` | kind=cors: allowed method (repeatable) |  |
| `--cors-allow-origin <ORIGIN>` | kind=cors: allowed origin (repeatable) |  |
| `--cors-expose-header <HEADER>` | kind=cors: exposed header (repeatable) |  |
| `--description <TEXT>` | operator-facing description (&lt;=1000 chars) |  |
| `--expires-at <RFC3339>` | stop applying the rule at this RFC 3339 time |  |
| `--expires-in <DURATION>` | stop applying the rule after this duration (e.g. 2h) |  |
| `--headers-request-add <NAME:VALUE>` | kind=headers: request header to add (repeatable) |  |
| `--headers-request-remove <NAME>` | kind=headers: request header to remove (repeatable) |  |
| `--headers-request-set <NAME:VALUE>` | kind=headers: request header to set (repeatable) |  |
| `--headers-response-add <NAME:VALUE>` | kind=headers: response header to add (repeatable) |  |
| `--headers-response-remove <NAME>` | kind=headers: response header to remove (repeatable) |  |
| `--headers-response-set <NAME:VALUE>` | kind=headers: response header to set (repeatable) |  |
| `--jwt-algorithm <ALG>` | kind=jwt: allowed signing algorithm (repeatable) |  |
| `--jwt-audience <AUDIENCE>` | kind=jwt: required audience (repeatable) |  |
| `--jwt-require-exp` | kind=jwt: reject tokens without an exp claim (default true; =false accepts them) |  |
| `--jwt-required-claim <NAME=VALUE>` | kind=jwt: required claim (repeatable) |  |
| `--name <NAME>` | operator-facing rule name (&lt;=100 chars) |  |
| `--redirect-header <NAME:VALUE>` | kind=redirect: extra response header (repeatable) |  |

Examples:

```sh
gregale edge rule create --app my-api --kind throttle --match-host my-api.gregale.app --match-path /search --throttle-requests-per-second 5 --throttle-burst 10
gregale edge rule create --app my-api --kind throttle --match-host my-api.gregale.app --match-path /login --throttle-requests-per-second 0.1 --throttle-burst 5 --throttle-key-by composite --throttle-key-field ip --throttle-key-field header:x-username --throttle-count-status 401
gregale edge rule create --app my-api --kind redirect --match-host my-api.gregale.app --match-path /old --redirect-status 308 --redirect-to https://my-api.gregale.app/new
gregale edge rule create --app my-api --kind cache --match-host my-api.gregale.app --match-path /catalog --cache-max-age-seconds 60
gregale edge rule create --app my-site --kind challenge --match-host @app --match-path '/*' --match '{"field":"verified_bot","op":"missing"}'
gregale edge rule create --app my-api --kind budget --match-host my-api.gregale.app --match-path /reports --budget-ms 20000
gregale edge rule create --app my-api --kind validate --match-host api.example.com --validate-schema @schema.json --validate-content-type application/json --validate-mode block
cat schema.json | gregale edge rule create --app my-api --kind validate --match-host api.example.com --validate-schema -
gregale edge rule create --app my-api --kind validate --match-host api.example.com --match-path '/users/?*' --match-method GET --validate-path-template '/users/{id}' --validate-path-schema '{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}' --validate-query-schema @query.json
```

#### edge rule get

Show one edge rule

`gregale edge rule get <id>`

#### edge rule update

Update one edge rule

`gregale edge rule update [--app <SLUG>] [--match-host <HOST>] [--match-path <PATH>] [--match-method <METHOD>]... [--match-header <NAME=VALUE>]... [--clear-match-headers] [--priority <N>] [--enable] [--disable] [--kind <KIND>] [--route-target-slug <SLUG>] [--rewrite-from <PATH>] [--rewrite-to <PATH>] [--redirect-status <CODE>] [--redirect-to <URL>] [--template] [--redirect-header <NAME:VALUE>]... [--headers-request-add <NAME:VALUE>]... [--headers-request-set <NAME:VALUE>]... [--headers-request-remove <NAME>]... [--headers-response-add <NAME:VALUE>]... [--headers-response-set <NAME:VALUE>]... [--headers-response-remove <NAME>]... [--cors-allow-origin <ORIGIN>]... [--cors-allow-method <METHOD>]... [--cors-allow-header <HEADER>]... [--cors-expose-header <HEADER>]... [--cors-allow-credentials] [--cors-max-age-seconds <SECONDS>] [--jwt-issuer <ISSUER>] [--jwt-jwks-url <URL>] [--jwt-audience <AUDIENCE>]... [--jwt-algorithm <ALG>]... [--jwt-required-claim <NAME=VALUE>]... [--jwt-platform-tenant-external-ref-claim <CLAIM>] [--jwt-platform-tenant-unresolved <reject|pass>] [--ip-allow <CIDR>]... [--ip-deny <CIDR>]... [--geo-allow <CC>]... [--geo-deny <CC>]... [--limit-max-body-bytes <BYTES>] [--limit-max-body-bytes-streaming <BYTES>] [--throttle-requests-per-second <RPS>] [--throttle-burst <N>] [--throttle-key-by <KEY>] [--throttle-jwt-claim <CLAIM>] [--throttle-max-keys-per-rule <N>] [--throttle-missing-key-policy <POLICY>] [--throttle-key-field <FIELD>] [--throttle-count-status <CODE>] [--cache-max-age-seconds <SECONDS>] [--cache-stale-while-revalidate-seconds <SECONDS>] [--cache-stale-if-error-seconds <SECONDS>] [--cache-refresh-only-when-awake] [--cache-vary-on <HEADER>]... [--cache-methods <METHOD>]... [--budget-ms <MS>] [--total-deadline-ms <MS>] [--budget-allow-override-header <HEADER>] [--retry-max-attempts <N>] [--retry-allow-non-idempotent] [--retry-min-remaining-ms <MS>] [--retry-backoff-ms <MS>] [--retry-budget-percent <PERCENT>] [--retry-budget-min-retries <N>] [--circuit-failure-threshold <RATIO>] [--circuit-min-requests <N>] [--circuit-window-seconds <SECONDS>] [--circuit-open-seconds <SECONDS>] [--circuit-max-open-seconds <SECONDS>] [--maintenance-retry-after-seconds <SECONDS>] [--maintenance-message <TEXT>] [--respond-status <CODE>] [--respond-body <JSON>] [--on-success-webhook <ID>] [--on-failure-webhook <ID>] [--async-max-attempts <N>] [--async-retry-base-seconds <N>] [--async-retry-max-seconds <N>] [--async-retry-jitter-seconds <N>] [--async-max-age-seconds <N>] [--waf-mode <MODE>] [--waf-paranoia-level <N>] [--waf-anomaly-threshold <N>] [--waf-exclude-rules <IDS>] [--waf-inspect-body-bytes <BYTES>] [--waf-graphql-paths <PATHS>] [--challenge-difficulty <BITS>] [--challenge-pass-ttl <SECONDS>] [--challenge-max-difficulty <BITS>] [--validate-schema <JSON|@FILE|->] [--validate-mode <MODE>] [--validate-content-type <TYPE>] [--validate-max-body-bytes <N>] [--validate-apply-while-streaming] [--validate-reject-unknown-fields] [--validate-path-template <TEMPLATE>] [--validate-path-schema <JSON|@FILE|->] [--validate-query-schema <JSON|@FILE|->] [--validate-headers-schema <JSON|@FILE|->] [--match <JSON|@FILE|->] [--clear-match] [--mode <MODE>] [--penalty-for <DURATION>] [--penalty-after <N>] [--penalty-within <DURATION>] [--clear-penalty] [--clear-expiry] [--description <TEXT>] [--expires-at <RFC3339>] [--expires-in <DURATION>] [--jwt-require-exp] [--name <NAME>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app the rule belongs to (optional; checked before updating) |  |
| `--match-host <HOST>` | new host to match; @app covers every host the app serves |  |
| `--match-path <PATH>` | new path to match |  |
| `--match-method <METHOD>` | replacement HTTP method (repeatable) |  |
| `--match-header <NAME=VALUE>` | replacement exact request header selector (repeatable) |  |
| `--clear-match-headers` | remove all request header selectors |  |
| `--priority <N>` | new match priority |  |
| `--enable` | enable the rule |  |
| `--disable` | disable the rule |  |
| `--kind <KIND>` | new action kind (required when changing action flags) | one of `route` · `rewrite` · `redirect` · `headers` · `cors` · `jwt` · `ip` · `validate` · `limit` · `geo` · `maintenance` · `throttle` · `budget` · `cache` · `respond` · `retry` · `circuit_breaker` · `waf` · `async` · `challenge` |
| `--route-target-slug <SLUG>` | kind=route: target app slug |  |
| `--rewrite-from <PATH>` | kind=rewrite: source path |  |
| `--rewrite-to <PATH>` | kind=rewrite: destination path |  |
| `--redirect-status <CODE>` | kind=redirect: response status |  |
| `--redirect-to <URL>` | kind=redirect: Location URL |  |
| `--template` | kind=redirect\|headers: expand ${name} request values (host, path, query, client_ip, country, asn, header:&lt;name&gt;, …) |  |
| `--redirect-header <NAME:VALUE>` | kind=redirect: extra response header (repeatable) |  |
| `--headers-request-add <NAME:VALUE>` | kind=headers: request header to add (repeatable) |  |
| `--headers-request-set <NAME:VALUE>` | kind=headers: request header to set (repeatable) |  |
| `--headers-request-remove <NAME>` | kind=headers: request header to remove (repeatable) |  |
| `--headers-response-add <NAME:VALUE>` | kind=headers: response header to add (repeatable) |  |
| `--headers-response-set <NAME:VALUE>` | kind=headers: response header to set (repeatable) |  |
| `--headers-response-remove <NAME>` | kind=headers: response header to remove (repeatable) |  |
| `--cors-allow-origin <ORIGIN>` | kind=cors: allowed origin (repeatable) |  |
| `--cors-allow-method <METHOD>` | kind=cors: allowed method (repeatable) |  |
| `--cors-allow-header <HEADER>` | kind=cors: allowed header (repeatable) |  |
| `--cors-expose-header <HEADER>` | kind=cors: exposed header (repeatable) |  |
| `--cors-allow-credentials` | kind=cors: allow credentials |  |
| `--cors-max-age-seconds <SECONDS>` | kind=cors: preflight max age |  |
| `--jwt-issuer <ISSUER>` | kind=jwt: token issuer |  |
| `--jwt-jwks-url <URL>` | kind=jwt: JWKS URL |  |
| `--jwt-audience <AUDIENCE>` | kind=jwt: required audience (repeatable) |  |
| `--jwt-algorithm <ALG>` | kind=jwt: allowed signing algorithm (repeatable) |  |
| `--jwt-required-claim <NAME=VALUE>` | kind=jwt: required claim (repeatable) |  |
| `--jwt-platform-tenant-external-ref-claim <CLAIM>` | kind=jwt: claim containing the platform tenant external reference |  |
| `--jwt-platform-tenant-unresolved <reject|pass>` | kind=jwt: reject (default) or pass a verified token whose customer claim names no tenant |  |
| `--ip-allow <CIDR>` | kind=ip: allowed CIDR (repeatable) |  |
| `--ip-deny <CIDR>` | kind=ip: denied CIDR (repeatable) |  |
| `--geo-allow <CC>` | kind=geo: allowed country code (repeatable) |  |
| `--geo-deny <CC>` | kind=geo: denied country code (repeatable) |  |
| `--limit-max-body-bytes <BYTES>` | kind=limit: buffered body cap |  |
| `--limit-max-body-bytes-streaming <BYTES>` | kind=limit: streaming body cap (0 inherits buffered cap) |  |
| `--throttle-requests-per-second <RPS>` | kind=throttle: refill rate |  |
| `--throttle-burst <N>` | kind=throttle: token-bucket burst |  |
| `--throttle-key-by <KEY>` | kind=throttle: bucket key | one of `none` · `api_key` · `consumer_id` · `jwt_subject` · `jwt_claim` · `country` · `ip` · `composite` |
| `--throttle-jwt-claim <CLAIM>` | kind=throttle: JWT claim when key-by is jwt_claim |  |
| `--throttle-max-keys-per-rule <N>` | kind=throttle: maximum distinct consumer buckets |  |
| `--throttle-missing-key-policy <POLICY>` | kind=throttle: behavior when identity is missing | one of `shared` · `reject` |
| `--throttle-key-field <FIELD>` | kind=throttle: composite key field (ip\|country\|api_key\|consumer_id\|jwt_subject\|jwt_claim\|method\|path\|header:&lt;name&gt;; repeat) |  |
| `--throttle-count-status <CODE>` | kind=throttle: charge the bucket only for responses with this status (repeat) |  |
| `--cache-max-age-seconds <SECONDS>` | kind=cache: fresh window |  |
| `--cache-stale-while-revalidate-seconds <SECONDS>` | kind=cache: stale-while-revalidate window |  |
| `--cache-stale-if-error-seconds <SECONDS>` | kind=cache: serve stale on origin failure (default 300; 0 disables) |  |
| `--cache-refresh-only-when-awake` | kind=cache: refresh only on a running instance. Requires stale-while-revalidate and stale-if-error 0 |  |
| `--cache-vary-on <HEADER>` | kind=cache: header to vary on (repeatable) |  |
| `--cache-methods <METHOD>` | kind=cache: cacheable method (repeatable) |  |
| `--budget-ms <MS>` | kind=budget: per-request wall-clock budget |  |
| `--total-deadline-ms <MS>` | kind=budget: total deadline from public ingress, including upload, wake and queue |  |
| `--budget-allow-override-header <HEADER>` | kind=budget: header allowed to override the budget |  |
| `--retry-max-attempts <N>` | kind=retry: total attempts including the original |  |
| `--retry-allow-non-idempotent` | kind=retry: allow POST/PATCH replay when Idempotency-Key is honored |  |
| `--retry-min-remaining-ms <MS>` | kind=retry: remaining budget required before replay |  |
| `--retry-backoff-ms <MS>` | kind=retry: delay before replay |  |
| `--retry-budget-percent <PERCENT>` | kind=retry: retry budget as percent of originals |  |
| `--retry-budget-min-retries <N>` | kind=retry: minimum retries allowed per window |  |
| `--circuit-failure-threshold <RATIO>` | kind=circuit_breaker: failure ratio that opens the breaker |  |
| `--circuit-min-requests <N>` | kind=circuit_breaker: observations before consulting the ratio |  |
| `--circuit-window-seconds <SECONDS>` | kind=circuit_breaker: rolling failure window |  |
| `--circuit-open-seconds <SECONDS>` | kind=circuit_breaker: first open interval |  |
| `--circuit-max-open-seconds <SECONDS>` | kind=circuit_breaker: maximum open interval |  |
| `--maintenance-retry-after-seconds <SECONDS>` | kind=maintenance: Retry-After hint |  |
| `--maintenance-message <TEXT>` | kind=maintenance: operator message |  |
| `--respond-status <CODE>` | kind=respond (preview apps only): response status |  |
| `--respond-body <JSON>` | kind=respond: JSON response body |  |
| `--on-success-webhook <ID>` | success webhook subscription |  |
| `--on-failure-webhook <ID>` | failure webhook subscription |  |
| `--async-max-attempts <N>` | total attempts (0 = plan default; capped by plan) |  |
| `--async-retry-base-seconds <N>` | exponential retry base delay |  |
| `--async-retry-max-seconds <N>` | maximum exponential retry delay |  |
| `--async-retry-jitter-seconds <N>` | retry jitter fraction (0..1) |  |
| `--async-max-age-seconds <N>` | invocation lifetime from acceptance (0 = plan default; capped by plan) |  |
| `--waf-mode <MODE>` | kind=waf: observe (default), warn, or block; warn and block check headers and URL in-path at paranoia level 1 | one of `observe` · `warn` · `block` |
| `--waf-paranoia-level <N>` | kind=waf: OWASP CRS paranoia level 1 or 2 (default 1) |  |
| `--waf-anomaly-threshold <N>` | kind=waf: anomaly score that counts as a detection, 1..100 (default 5) |  |
| `--waf-exclude-rules <IDS>` | kind=waf: comma-separated CRS rule IDs left out of scoring |  |
| `--waf-inspect-body-bytes <BYTES>` | kind=waf: request body bytes to inspect, 1..65536 (default 8192) |  |
| `--waf-graphql-paths <PATHS>` | kind=waf: comma-separated GraphQL endpoint paths besides /graphql and /api/graphql |  |
| `--challenge-difficulty <BITS>` | kind=challenge: proof-of-work difficulty in leading zero bits, 10..22 (default 16) |  |
| `--challenge-pass-ttl <SECONDS>` | kind=challenge: seconds a solved challenge lets the browser through, 300..86400 (default 3600) |  |
| `--challenge-max-difficulty <BITS>` | kind=challenge: raise the difficulty up to this many bits, at most 22, while the rule serves far more challenge pages than usual (default: fixed) |  |
| `--validate-schema <JSON|@FILE|->` | replacement body schema; an action update replaces the body schema and parameter schemas together (inline JSON, @file, or -; max 64 KiB) |  |
| `--validate-mode <MODE>` | invalid-request behavior | one of `block` · `observe` · `warn` |
| `--validate-content-type <TYPE>` | accepted application media type (repeat; e.g. application/json) |  |
| `--validate-max-body-bytes <N>` | body cap in bytes (0 = 25 MiB or the plan cap, whichever is lower) |  |
| `--validate-apply-while-streaming` | also validate streaming requests |  |
| `--validate-reject-unknown-fields` | reject fields not declared by the schema |  |
| `--validate-path-template <TEMPLATE>` | OpenAPI path template for the path schema (match-path must use ?* for each placeholder) |  |
| `--validate-path-schema <JSON|@FILE|->` | object JSON Schema for path parameters (inline JSON, @file, or -) |  |
| `--validate-query-schema <JSON|@FILE|->` | object JSON Schema for query parameters (inline JSON, @file, or -) |  |
| `--validate-headers-schema <JSON|@FILE|->` | object JSON Schema for request headers, lowercase names (inline JSON, @file, or -) |  |
| `--match <JSON|@FILE|->` | replace the match condition (JSON, @file, or -) |  |
| `--clear-match` | remove the match condition |  |
| `--mode <MODE>` | enforce or log (log-mode rules only count matches) | one of `enforce` · `log` |
| `--penalty-for <DURATION>` | kind=ip\|geo\|throttle\|waf (block): block a client this rule keeps refusing from the whole app for this long (1m to 24h) |  |
| `--penalty-after <N>` | with --penalty-for: refusals that box the client (default 1) |  |
| `--penalty-within <DURATION>` | with --penalty-for: window the refusals count in (default 1m) |  |
| `--clear-penalty` | remove the rule&#39;s penalty box, releasing the clients it holds |  |
| `--clear-expiry` | remove the rule&#39;s expiry |  |
| `--description <TEXT>` | operator-facing description (&lt;=1000 chars) |  |
| `--expires-at <RFC3339>` | stop applying the rule at this RFC 3339 time |  |
| `--expires-in <DURATION>` | stop applying the rule after this duration (e.g. 2h) |  |
| `--jwt-require-exp` | kind=jwt: reject tokens without an exp claim (default true; =false accepts them) |  |
| `--name <NAME>` | operator-facing rule name (&lt;=100 chars) |  |

Examples:

```sh
gregale edge rule update RULE_ID --kind validate --validate-schema @schema.json --validate-mode block
gregale edge rule update RULE_ID --kind validate --validate-mode observe
```

#### edge rule delete

Delete one edge rule

`gregale edge rule delete [--yes] [--app <slug>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | skip the typed confirmation (alias: --quiet) |  |
| `--app <slug>` | require the rule to belong to this app |  |

#### edge rule history

List recorded versions of an app&#39;s edge rules

`gregale edge rule history --app <slug> [--version <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--version <N>` | show the rules recorded in this version |  |

--version N shows that version&#39;s rules.

#### edge rule recipes

List protection recipes: ready-made rules that start in log mode

`gregale edge rule recipes`

#### edge rule suggest

Suggest protection recipes or per-route rate limits from traffic

`gregale edge rule suggest [--app <slug>] [--rate-limits] [--range <WINDOW>] [--dry-run] [--candidate-rps <N>] [--candidate-burst <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |
| `--rate-limits` | suggest per-route rate limits instead of protection recipes |  |
| `--range <WINDOW>` | rate limits: observation window (5m\|15m\|1h\|6h\|24h\|7d\|15d) | one of `5m` · `15m` · `1h` · `6h` · `24h` · `7d` · `15d` |
| `--dry-run` | rate limits: preview --candidate-rps against observed traffic |  |
| `--candidate-rps <N>` | rate limits: candidate rps for the dry-run preview |  |
| `--candidate-burst <N>` | rate limits: candidate burst for the dry-run preview |  |

Examples:

```sh
gregale edge rule suggest --app my-api
gregale edge rule suggest --app my-api --rate-limits --range 24h
gregale edge rule suggest --app my-api --rate-limits --dry-run --candidate-rps 50
```

Prints the command to add each.

With --rate-limits, suggests per-route rate limits and can preview a candidate limit against observed traffic.

#### edge rule stats

Show match counts per rule

`gregale edge rule stats --app <slug> [--window <WINDOW>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--window <WINDOW>` | window | one of `1h` · `24h` · `7d` |

Enforced rules count matches; log-mode rules count logged requests.

#### edge rule review

Show which log-mode rules are ready to enforce

`gregale edge rule review [--app <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project context) |  |

Examples:

```sh
gregale edge rule review --app my-api
```

Also lists rules still collecting or quiet for 7 days, with the command for each.

#### edge rule events

Show sampled requests that rules matched, newest first

`gregale edge rule events --app <slug> [--rule <ID>] [--request-id <ID>] [--outcome <OUTCOME>] [--since <DURATION>] [--limit <N>] [--cursor <CURSOR>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--rule <ID>` | only this rule id |  |
| `--request-id <ID>` | only this request, e.g. the reference a visitor without JavaScript saw on the challenge page |  |
| `--outcome <OUTCOME>` | outcome filter; detected, warned and blocked are kind=waf detections; challenged, rejected, solved and failed are kind=challenge outcomes; boxed is a client put in a penalty box | one of `matched` · `logged` · `detected` · `warned` · `blocked` · `challenged` · `rejected` · `solved` · `failed` · `boxed` |
| `--since <DURATION>` | how far back, e.g. 1h, 24h, 7d (clamped to the plan window) |  |
| `--limit <N>` | events per page (1..200) |  |
| `--cursor <CURSOR>` | continue from a previous page&#39;s next cursor |  |

Examples:

```sh
gregale edge rule events --app my-api --outcome logged --since 7d
gregale edge rule events --app my-api --outcome blocked
gregale edge rule events --app my-site --request-id REQUEST_ID
```

Includes kind=waf detections; up to 10 of each per rule per minute, kept 7 days.

#### edge rule rollback

Restore an app&#39;s edge rules to a recorded version

`gregale edge rule rollback --app <slug> --to <N> [--yes]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--to <N>` | version to restore | required |
| `--yes` | skip the typed confirmation (alias: --quiet) |  |

Examples:

```sh
gregale edge rule rollback --app my-api --to 12
```

The restore is recorded as a new version.

### edge rule-list

Manage reusable IP, country, host and text lists for edge rules

#### edge rule-list list

List the account&#39;s edge-rule lists

`gregale edge rule-list list`

#### edge rule-list get

Show one list with its items

`gregale edge rule-list get <name>`

#### edge rule-list create

Create a list

`gregale edge rule-list create --kind <KIND> [--item <VALUE>] [--items-file <path|->] [--description <TEXT>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--kind <KIND>` | list kind | required; one of `ip` · `country` · `host` · `string` · `asn` |
| `--item <VALUE>` | list item (repeat) |  |
| `--items-file <path|->` | file with one item per line (# comments allowed), or - for stdin |  |
| `--description <TEXT>` | free-text description |  |

Examples:

```sh
gregale edge rule-list create office-ips --kind ip --item 203.0.113.0/24 --item 2001:db8::1
gregale edge rule-list create blocked --kind country --items-file countries.txt
gregale edge rule create --app my-api --kind throttle --match-host api.example.com --throttle-requests-per-second 5 --throttle-burst 10 --match '{"not":{"field":"client_ip","op":"in_list","list":"office-ips"}}'
```

#### edge rule-list update

Edit a list; referencing rules pick up the change within seconds

`gregale edge rule-list update [--add <VALUE>] [--remove <VALUE>] [--replace-file <path|->] [--description <TEXT>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--add <VALUE>` | item to add (repeat) |  |
| `--remove <VALUE>` | item to remove (repeat) |  |
| `--replace-file <path|->` | replace every item from a file, or - for stdin |  |
| `--description <TEXT>` | new description |  |

#### edge rule-list delete

Delete a list no rule references

`gregale edge rule-list delete [--yes] <name>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | accepted for consistency with edge rule delete; does not prompt |  |

### edge cache

Cache, refresh, verify, or purge an app&#39;s responses at the edge

#### edge cache purge

Purge cached responses for one app

`gregale edge cache purge [--app <SLUG>] [--path <GLOB>] [--tag <TAG>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked project context) |  |
| `--path <GLOB>` | optional normalized request path glob |  |
| `--tag <TAG>` | optional cache tag |  |

#### edge cache refresh

Publish a group of cached responses and wait for gateway confirmation

`gregale edge cache refresh [--app <SLUG>] [--path <PATH>] [--rule <ID>] [--host <HOST>] [--expect-release <ID>] [--retain-previous] [--allow-wake] [--wait <DURATION>] [--idempotency-key <KEY>] [--receipt <UUID>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked project context) |  |
| `--path <PATH>` | exact public GET path (repeat) |  |
| `--rule <ID>` | 32-character cache rule ID (repeat when publishing) |  |
| `--host <HOST>` | verified hostname (defaults to the app&#39;s Gregale hostname) |  |
| `--expect-release <ID>` | expected X-Content-Version on every selected origin response |  |
| `--retain-previous` | keep an eligible previous verified snapshot for undo |  |
| `--allow-wake` | allow the refresh to wake a parked app |  |
| `--wait <DURATION>` | maximum time for gateway confirmation (default 2m, 0 to return immediately) |  |
| `--idempotency-key <KEY>` | key to reuse when retrying the same submission |  |
| `--receipt <UUID>` | resume checking a receipt with one --rule |  |

Examples:

```sh
gregale edge cache refresh shop --path /api/pricing --path /api/plans --expect-release pricing-42 --retain-previous --wait 2m
gregale edge cache refresh shop --rule 11111111111111111111111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df
```

#### edge cache verify

Check the current cached version against a confirmed refresh receipt

`gregale edge cache verify [--app <SLUG>] --rule <ID> --receipt <UUID> [--min-fresh-for <DURATION>] [--wait <DURATION>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked project context) |  |
| `--rule <ID>` | cache rule UUID from the receipt | required |
| `--receipt <UUID>` | confirmed cache refresh receipt ID | required |
| `--min-fresh-for <DURATION>` | minimum remaining freshness on every gateway |  |
| `--wait <DURATION>` | time to retry temporary gateway failures (0 for one check) |  |

Examples:

```sh
gregale edge cache verify shop --rule 11111111-1111-1111-1111-111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df --json
gregale edge cache verify shop --rule 11111111-1111-1111-1111-111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df --min-fresh-for 30s --json
gregale edge cache verify shop --rule 11111111-1111-1111-1111-111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df --wait 45s --json
```

Checks every receipt route on the serving gateways using cache metadata, without waking the app.

Use --min-fresh-for to also require a positive freshness window, rounded up to whole seconds.

Use --wait to retry temporary gateway failures after reading the receipt. Each retry checks all routes again.

Exits 0 on success, 10 for a version mismatch, 11 for an incomplete check, or 12 for a freshness failure.

#### edge cache set

Cache GET responses for a route

`gregale edge cache set --method <GET|HEAD> <path> for <duration>`

| Flag | Meaning | |
|---|---|---|
| `--method <GET|HEAD>` | GET: cache GET responses for a route (with it: --app, --host, --stale-while-revalidate, --stale-if-error, --vary-on, --priority); HEAD: cache HEAD responses for a route (with it: --app, --host, --stale-while-revalidate, --stale-if-error, --vary-on, --priority) | required |

### edge cors

Configure CORS for an app

#### edge cors allow

Attach a CORS rule to an app

`gregale edge cors allow [--method <VERB>] [--credentials] [--max-age <N>] [--host <HOST>] <slug> <origin> [<origin>...]`

| Flag | Meaning | |
|---|---|---|
| `--method <VERB>` | allowed method (repeat) |  |
| `--credentials` | enable Access-Control-Allow-Credentials |  |
| `--max-age <N>` | Access-Control-Max-Age in seconds (default 600) |  |
| `--host <HOST>` | match host (default: the app&#39;s first verified custom domain) |  |

Examples:

```sh
gregale edge cors allow my-api https://app.example.com --method GET --method POST
```

#### edge cors list

List an app&#39;s CORS rules

`gregale edge cors list [<slug>]`

The app defaults to the linked one.

#### edge cors delete

Delete a CORS rule by id

`gregale edge cors delete [<slug>] <rule-id>`

#### edge cors get

Show per-app default CORS + active rules (defaults to linked context)

`gregale edge cors get [<slug>]`


## api

Manage your API: routes, OpenAPI spec, consumers and tenants

`gregale api [<subcommand>]`

### api consumer

Issue keys to your API&#39;s consumers and meter their requests

Examples:

```sh
gregale api consumer create my-api --external-ref customer-42 --name "Customer 42"
gregale api consumer key create my-api CONSUMER_ID --name production --scopes read,write
```

#### api consumer key

create · revoke

`gregale api consumer key <create|revoke>`

##### api consumer key create

Issue a consumer API key (secret shown once)

`gregale api consumer key create --name <TEXT> [--scopes <LIST>] [--expires <RFC3339>] <slug> <consumer-id>`

| Flag | Meaning | |
|---|---|---|
| `--name <TEXT>` | key display name | required |
| `--scopes <LIST>` | comma-separated scopes: read, write, admin (default write) |  |
| `--expires <RFC3339>` | key expiry |  |

##### api consumer key revoke

Revoke one consumer API key

`gregale api consumer key revoke [--yes] <slug> <consumer-id> <key-id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | accepted for scripts; revoke does not prompt |  |

#### api consumer list

List an app&#39;s API consumers

`gregale api consumer list [--env <ENV>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--env <ENV>` | project environment whose consumers to list; omitted is production (also --environment) |  |

#### api consumer create

Register an API consumer

`gregale api consumer create --external-ref <REF> --name <TEXT> [--env <ENV>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--external-ref <REF>` | stable consumer reference | required |
| `--name <TEXT>` | consumer display name | required |
| `--env <ENV>` | project environment whose consumers to create it in; trials are production&#39;s; omitted is production (also --environment) |  |

#### api consumer get

Show one API consumer

`gregale api consumer get <slug> <consumer-id>`

#### api consumer revoke

Revoke an API consumer; its keys stop authenticating

`gregale api consumer revoke [--yes] <slug> <consumer-id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | accepted for scripts; revoke does not prompt |  |

#### api consumer keys

List a consumer&#39;s API keys

`gregale api consumer keys <slug> <consumer-id>`

### api tenant

Manage one customer across app consumers and tenant hostnames

#### api tenant consumer

Attach an existing app consumer

`gregale api tenant consumer <link>`

##### api tenant consumer link

Attach an existing app consumer

`gregale api tenant consumer link --id <UUID> --consumer-id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | platform tenant UUID | required |
| `--consumer-id <UUID>` | existing app consumer UUID | required |

#### api tenant list

List platform customers

`gregale api tenant list [--limit <N>] [--offset <N>]`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size (1..100) |  |
| `--offset <N>` | page offset |  |

#### api tenant create

Register a customer by external reference

`gregale api tenant create --external-ref <REF> --name <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--external-ref <REF>` | stable customer reference | required |
| `--name <TEXT>` | customer display name | required |

#### api tenant get

Show linked consumers and surfaces

`gregale api tenant get --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | platform tenant UUID | required |

#### api tenant suspend

Stop linked credentials and hostnames

`gregale api tenant suspend --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | platform tenant UUID | required |

#### api tenant resume

Restore linked credentials and hostnames

`gregale api tenant resume --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | platform tenant UUID | required |


## flag

Roll out feature flags to selected customers

`gregale flag [<subcommand>] [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

Examples:

```sh
gregale flag create new-export --project exports
gregale flag rollout set new-export 10 --project exports
gregale flag rule create new-export --id pilot --group pilot-customers --project exports
gregale flag rule create new-export --id eu-pro --attr country=DE,FR --attr plan=pro --project exports
gregale flag kill set new-export --project exports
gregale flag stale list --project exports
```

### flag init

Create a first flag and print the code that checks it

`gregale flag init [--project <slug>] [--env <slug>] [--lang <LANG>] [--no-create] [<key>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--lang <LANG>` | node, python or go (default: detected from package.json, go.mod, pyproject.toml or requirements.txt) |  |
| `--no-create` | only print the code; create no flag |  |

Examples:

```sh
gregale flag init
gregale flag init new-export --lang python
```

### flag enable

Enable a flag

`gregale flag enable [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag disable

Disable a flag (a boolean flag&#39;s default becomes false)

`gregale flag disable [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag rollout

Roll a flag out to a share of customers, at once or in stages

#### flag rollout set

Roll a flag out to a share of customers, at once or in stages

`gregale flag rollout set [--project <slug>] [--env <slug>] [--stages <PCTS>] [--every <DURATION>] [--metric <EVENT>] [--max-decrease <N>] [--min-units <N>] [--min-requests <N>] [--max-error-rate <PCT>] [--max-p95 <DURATION>] <key> <percent>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--stages <PCTS>` | staged rollout percentages ending at 100, e.g. 5,25,50,100 (&lt;percent&gt; is the current stage); none drops the plan |  |
| `--every <DURATION>` | advance a stage on its own after this healthy window, 1m to 168h (default: manual, gregale flag promote) |  |
| `--metric <EVENT>` | track() event a stage may not make worse: a clear drop rolls the stage back |  |
| `--max-decrease <N>` | conversion points the metric may drop (default 1) |  |
| `--min-units <N>` | customers each group needs before the metric decides (default 100) |  |
| `--min-requests <N>` | flag-using requests a stage needs before it advances (default 100) |  |
| `--max-error-rate <PCT>` | highest 5xx rate a stage may show, percent (default 1) |  |
| `--max-p95 <DURATION>` | highest p95 latency a stage may show (default 2s) |  |

Examples:

```sh
gregale flag rollout set new-export 10
gregale flag rollout set new-export 5 --stages 5,25,50,100 --every 1h --metric checkout --max-decrease 1
```

0 removes the rollout. With --stages, &lt;percent&gt; is the current stage.

### flag rule

create · delete

#### flag rule create

Add a targeting rule before the percentage rollout

`gregale flag rule create [--project <slug>] [--env <slug>] --id <ID> [--customer <CUSTOMER>] [--group <NAME>] [--attr <COND>] [--percent <number>] [--value <value>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--id <ID>` | rule ID | required |
| `--customer <CUSTOMER>` | platform customer: UUID or ref:EXTERNAL_REF (repeatable) |  |
| `--group <NAME>` | customer group |  |
| `--attr <COND>` | attribute condition: NAME=V1,V2 (in), NAME!=V1,V2 (not in), NAME$=SUFFIX (ends with); NAME is country, ua_family, cohort, tenant_plan or an app attribute (repeatable) |  |
| `--percent <number>` | percentage of matching customers |  |
| `--value <value>` | value served (default true, or weighted variants) |  |

#### flag rule delete

Remove a targeting rule

`gregale flag rule delete [--project <slug>] [--env <slug>] --id <ID> <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--id <ID>` | rule ID | required |

### flag kill

Serve the code fallback for a flag from the next request

#### flag kill set

Serve the code fallback for a flag from the next request

`gregale flag kill set [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag kill unset

Revive a killed flag

`gregale flag kill unset [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag edge

set · delete · list

#### flag edge set

Serve a variant flag&#39;s variant at the edge by rewriting a path

`gregale flag edge set [--project <slug>] [--env <slug>] --path <path> --variant <variant> --rewrite <path> <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--path <path>` | routed path: /page, or /prefix/* for a subtree | required |
| `--variant <variant>` | the variant this rewrite serves | required |
| `--rewrite <path>` | the path the variant serves instead | required |

#### flag edge delete

Stop routing a flag at the edge (one path, or every path)

`gregale flag edge delete [--project <slug>] [--env <slug>] [--path <path>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--path <path>` | the routed path to remove |  |

#### flag edge list

List the paths flags route at the edge

`gregale flag edge list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag stale

List flags that are expired, stale, unused or without an owner

`gregale flag stale [list] [--project <slug>] [--env <slug>] [--all]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--all` | list every flag |  |

#### flag stale list

List flags that are expired, stale, unused or without an owner

`gregale flag stale list [--project <slug>] [--env <slug>] [--all]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--all` | list every flag |  |

### flag notify

get · set · clear

#### flag notify get

Show the environment&#39;s flag notification channels

`gregale flag notify get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag notify set

Send the environment&#39;s flag notifications to these channels

`gregale flag notify set [--project <slug>] [--env <slug>] --channel <id>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--channel <id>` | notification channel ID (repeatable; gregale alert channel list) | required |

#### flag notify clear

Turn the environment&#39;s flag notifications off

`gregale flag notify clear [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag experiment

list · create · get · start · stop · promote · delete · result · layer · holdout

#### flag experiment list

List the environment&#39;s experiments

`gregale flag experiment list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment create

Create an experiment on a variant flag&#39;s weighted rule

`gregale flag experiment create [--project <slug>] [--env <slug>] --flag <KEY> --rule <ID> --control <VARIANT> [--metric <EVENT>] [--metric-kind <KIND>] [--unit <UNIT>] [--layer <KEY>] [--traffic <PERCENT>] [--allocation <MODE>] [--denominator-event <EVENT>] [--percentile <N>] [--step <EVENT>]... [--window <DURATION>] [--return-event <EVENT>] [--period <PERIOD>] [--period-number <N>] [--no-cuped] [--mixing-lift <N>] [--max-error-increase <N>] [--max-slow-increase <N>] [--max-ai-cost-increase <PCT>] [--no-guardrails] [--start] [--notify <id>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--flag <KEY>` | the variant flag | required |
| `--rule <ID>` | the flag&#39;s weighted rule ID | required |
| `--control <VARIANT>` | the baseline variant | required |
| `--metric <EVENT>` | the metric event name (conversion, mean) |  |
| `--metric-kind <KIND>` | conversion (default), mean (mean event value per customer), funnel, retention, ratio, percentile or ai_cost (mean AI cost per customer, lower is better; preview) |  |
| `--unit <UNIT>` | customer (default) or subject: end users of a rule with rollout_unit subject |  |
| `--layer <KEY>` | exclusive layer the experiment joins |  |
| `--traffic <PERCENT>` | percent of the layer the experiment holds |  |
| `--allocation <MODE>` | fixed (default) or bandit: Thompson sampling shifts traffic to the leading arm |  |
| `--denominator-event <EVENT>` | a ratio metric&#39;s denominator event |  |
| `--percentile <N>` | a percentile metric&#39;s percentile, 50 to 99 |  |
| `--step <EVENT>` | funnel step event (repeatable, 2 to 6) |  |
| `--window <DURATION>` | funnel window after first exposure, 1h to 720h |  |
| `--return-event <EVENT>` | retention return event |  |
| `--period <PERIOD>` | retention period: day or week |  |
| `--period-number <N>` | retention period N after exposure, 1 to 12 |  |
| `--no-cuped` | turn CUPED variance reduction off |  |
| `--mixing-lift <N>` | sequential test mixing lift: absolute (default 0.02), standardized for mean (default 0.1) |  |
| `--max-error-increase <N>` | server error rate guardrail tolerance (default 0.005) |  |
| `--max-slow-increase <N>` | p95 latency guardrail tolerance: share of requests slower than control&#39;s p95 (default 0.02) |  |
| `--max-ai-cost-increase <PCT>` | turn on the AI cost guardrail (preview): largest increase of mean AI cost per customer, e.g. 20% or 0.2 |  |
| `--no-guardrails` | turn both guardrails off |  |
| `--start` | start at once |  |
| `--notify <id>` | notification channel ID for decisions and problems (repeatable; default: the environment&#39;s) |  |

#### flag experiment get

Show one experiment

`gregale flag experiment get [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment start

Start a draft experiment

`gregale flag experiment start [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment stop

Stop a running experiment and freeze its results

`gregale flag experiment stop [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment promote

Serve one variant to every customer and stop the experiment

`gregale flag experiment promote [--project <slug>] [--env <slug>] <key> <variant>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment delete

Delete an experiment that is not running

`gregale flag experiment delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment result

Show variant lift, significance, guardrails and a recommendation

`gregale flag experiment result <get>`

##### flag experiment result get

Show variant lift, significance, guardrails and a recommendation

`gregale flag experiment result get [--project <slug>] [--env <slug>] [--segment <COHORT>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--segment <COHORT>` | split the results by a cohort&#39;s members, or plan:NAME by tenant plan |  |

#### flag experiment layer

list · create · delete

`gregale flag experiment layer <list|create|delete>`

##### flag experiment layer list

List layers and the slices experiments hold

`gregale flag experiment layer list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiment layer create

Create an experiment layer

`gregale flag experiment layer create [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiment layer delete

Delete a layer no running experiment uses

`gregale flag experiment layer delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiment holdout

get · set · report

`gregale flag experiment holdout <get|set|report>`

##### flag experiment holdout get

Show the environment holdout

`gregale flag experiment holdout get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiment holdout set

Set the holdout percent, 0 to 20 (no experiment may run)

`gregale flag experiment holdout set [--project <slug>] [--env <slug>] <percent>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiment holdout report

Compare held-out customers with everyone else on an event

`gregale flag experiment holdout report [--project <slug>] [--env <slug>] --event <EVENT> [--from <TIME>] [--until <TIME>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--event <EVENT>` | the event whose senders count as converted | required |
| `--from <TIME>` | start (RFC 3339; default 30 days ago) |  |
| `--until <TIME>` | end (RFC 3339; default now) |  |

### flag list

List flags with their state, default and rule count

`gregale flag list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag create

Create an enabled boolean or variant flag

`gregale flag create [--project <slug>] [--env <slug>] [--variants <a,b>] [--default <value>] [--description <TEXT>] [--owner <TEXT>] [--expires <YYYY-MM-DD>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--variants <a,b>` | comma-separated variant keys; weights split evenly |  |
| `--default <value>` | default value (default false, or the first variant) |  |
| `--description <TEXT>` | flag description |  |
| `--owner <TEXT>` | who decides about the flag: a team or an email |  |
| `--expires <YYYY-MM-DD>` | expiry date, or never to clear |  |

### flag set

Change a flag&#39;s default, description, owner or expiry

`gregale flag set [--project <slug>] [--env <slug>] [--default <value>] [--description <TEXT>] [--owner <TEXT>] [--expires <YYYY-MM-DD>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--default <value>` | default value |  |
| `--description <TEXT>` | flag description |  |
| `--owner <TEXT>` | who decides about the flag: a team or an email |  |
| `--expires <YYYY-MM-DD>` | expiry date, or never to clear |  |

### flag experiments

Compare a weighted rule&#39;s variants on a conversion, funnel or mean

#### flag experiments list

List the environment&#39;s experiments

`gregale flag experiments list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments create

Create an experiment on a variant flag&#39;s weighted rule

`gregale flag experiments create [--project <slug>] [--env <slug>] --flag <KEY> --rule <ID> --control <VARIANT> [--metric <EVENT>] [--metric-kind <KIND>] [--unit <UNIT>] [--layer <KEY>] [--traffic <PERCENT>] [--allocation <MODE>] [--denominator-event <EVENT>] [--percentile <N>] [--step <EVENT>]... [--window <DURATION>] [--return-event <EVENT>] [--period <PERIOD>] [--period-number <N>] [--no-cuped] [--mixing-lift <N>] [--max-error-increase <N>] [--max-slow-increase <N>] [--max-ai-cost-increase <PCT>] [--no-guardrails] [--start] [--notify <id>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--flag <KEY>` | the variant flag | required |
| `--rule <ID>` | the flag&#39;s weighted rule ID | required |
| `--control <VARIANT>` | the baseline variant | required |
| `--metric <EVENT>` | the metric event name (conversion, mean) |  |
| `--metric-kind <KIND>` | conversion (default), mean (mean event value per customer), funnel, retention, ratio, percentile or ai_cost (mean AI cost per customer, lower is better; preview) |  |
| `--unit <UNIT>` | customer (default) or subject: end users of a rule with rollout_unit subject |  |
| `--layer <KEY>` | exclusive layer the experiment joins |  |
| `--traffic <PERCENT>` | percent of the layer the experiment holds |  |
| `--allocation <MODE>` | fixed (default) or bandit: Thompson sampling shifts traffic to the leading arm |  |
| `--denominator-event <EVENT>` | a ratio metric&#39;s denominator event |  |
| `--percentile <N>` | a percentile metric&#39;s percentile, 50 to 99 |  |
| `--step <EVENT>` | funnel step event (repeatable, 2 to 6) |  |
| `--window <DURATION>` | funnel window after first exposure, 1h to 720h |  |
| `--return-event <EVENT>` | retention return event |  |
| `--period <PERIOD>` | retention period: day or week |  |
| `--period-number <N>` | retention period N after exposure, 1 to 12 |  |
| `--no-cuped` | turn CUPED variance reduction off |  |
| `--mixing-lift <N>` | sequential test mixing lift: absolute (default 0.02), standardized for mean (default 0.1) |  |
| `--max-error-increase <N>` | server error rate guardrail tolerance (default 0.005) |  |
| `--max-slow-increase <N>` | p95 latency guardrail tolerance: share of requests slower than control&#39;s p95 (default 0.02) |  |
| `--max-ai-cost-increase <PCT>` | turn on the AI cost guardrail (preview): largest increase of mean AI cost per customer, e.g. 20% or 0.2 |  |
| `--no-guardrails` | turn both guardrails off |  |
| `--start` | start at once |  |
| `--notify <id>` | notification channel ID for decisions and problems (repeatable; default: the environment&#39;s) |  |

#### flag experiments get

Show one experiment

`gregale flag experiments get [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments start

Start a draft experiment

`gregale flag experiments start [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments stop

Stop a running experiment and freeze its results

`gregale flag experiments stop [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments ship

Serve one variant to every customer and stop the experiment

`gregale flag experiments ship [--project <slug>] [--env <slug>] <key> <variant>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments delete

Delete an experiment that is not running

`gregale flag experiments delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments results

Show variant lift, significance, guardrails and a recommendation

`gregale flag experiments results [--project <slug>] [--env <slug>] [--segment <COHORT>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--segment <COHORT>` | split the results by a cohort&#39;s members, or plan:NAME by tenant plan |  |

#### flag experiments layers

Keep experiments on disjoint customers with exclusive layers

`gregale flag experiments layers <list|create|delete>`

##### flag experiments layers list

List layers and the slices experiments hold

`gregale flag experiments layers list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiments layers create

Create an experiment layer

`gregale flag experiments layers create [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiments layers delete

Delete a layer no running experiment uses

`gregale flag experiments layers delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag experiments holdout

Hold a share of customers out of every experiment

`gregale flag experiments holdout <get|set|report>`

##### flag experiments holdout get

Show the environment holdout

`gregale flag experiments holdout get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiments holdout set

Set the holdout percent, 0 to 20 (no experiment may run)

`gregale flag experiments holdout set [--project <slug>] [--env <slug>] <percent>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

##### flag experiments holdout report

Compare held-out customers with everyone else on an event

`gregale flag experiments holdout report [--project <slug>] [--env <slug>] --event <EVENT> [--from <TIME>] [--until <TIME>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--event <EVENT>` | the event whose senders count as converted | required |
| `--from <TIME>` | start (RFC 3339; default 30 days ago) |  |
| `--until <TIME>` | end (RFC 3339; default now) |  |

### flag notifications

Send experiment decisions and stale-flag digests to channels

#### flag notifications get

Show the environment&#39;s flag notification channels

`gregale flag notifications get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### flag notifications set

Send the environment&#39;s flag notifications to these channels

`gregale flag notifications set [--project <slug>] [--env <slug>] --channel <id>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--channel <id>` | notification channel ID (repeatable; gregale alert channel list) | required |

#### flag notifications clear

Turn the environment&#39;s flag notifications off

`gregale flag notifications clear [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag delete

Remove a flag

`gregale flag delete [--project <slug>] [--env <slug>] [--yes] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--yes` | accepted for consistency; rm does not prompt |  |

### flag get

Read current flag configuration

`gregale flag get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### flag apply

Publish a versioned configuration

`gregale flag apply [--project <slug>] [--env <slug>] --file <path>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--file <path>` | JSON update bundle | required |

### flag history

List immutable configuration versions

`gregale flag history [--project <slug>] [--env <slug>] [--before-version <number>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--before-version <number>` | page before this version |  |

### flag inspect

Explain a customer&#39;s decision

`gregale flag inspect [--project <slug>] [--env <slug>] --key <key> [--customer-id <CUSTOMER>] [--subject-id <ID>] [--fallback-variant <NAME>] [--attr <NAME=VALUE>] [--version <number>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--key <key>` | flag key | required |
| `--customer-id <CUSTOMER>` | customer UUID or ref:EXTERNAL_REF |  |
| `--subject-id <ID>` | authenticated application subject (requires --customer-id) |  |
| `--fallback-variant <NAME>` | named-variant fallback |  |
| `--attr <NAME=VALUE>` | simulated request attribute NAME=VALUE (repeatable) |  |
| `--version <number>` | historical configuration version |  |

### flag rollback

Publish an earlier configuration

`gregale flag rollback [--project <slug>] [--env <slug>] --version <number> --expected-version <number>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--version <number>` | version to restore | required |
| `--expected-version <number>` | current version | required |

### flag requests

Inspect request evidence by flag value

`gregale flag requests [--project <slug>] [--env <slug>] --key <key> [--customer-id <CUSTOMER>] [--value <bool>] [--variant <NAME>] [--used <bool>] [--since <duration>] [--cursor <cursor>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--key <key>` | flag key | required |
| `--customer-id <CUSTOMER>` | customer UUID or ref:EXTERNAL_REF |  |
| `--value <bool>` | true or false |  |
| `--variant <NAME>` | filter by named variant |  |
| `--used <bool>` | true or false exposure |  |
| `--since <duration>` | lookback (default 24h) |  |
| `--cursor <cursor>` | next-page cursor |  |

### flag outcomes

Inspect flag decision outcomes

`gregale flag outcomes [--project <slug>] [--env <slug>] --key <key> [--customer-id <CUSTOMER>] [--rule-id <ID>] [--config-version <number>] [--since <duration>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--key <key>` | flag key | required |
| `--customer-id <CUSTOMER>` | customer UUID or ref:EXTERNAL_REF |  |
| `--rule-id <ID>` | filter to a targeting rule |  |
| `--config-version <number>` | filter to one configuration version |  |
| `--since <duration>` | lookback (default 24h) |  |

### flag promote

Promote a targeting rule rollout

`gregale flag promote [--project <slug>] [--env <slug>] --key <key> --rule-id <ID> --expected-version <number>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--key <key>` | flag key | required |
| `--rule-id <ID>` | targeting rule ID | required |
| `--expected-version <number>` | current configuration version | required |


## postgres

Create, attach and restore managed PostgreSQL databases

`gregale postgres [<subcommand>]`

### postgres overage

Show or change compute overage past the monthly allowance

`gregale postgres overage <get|set> [on|off]`

Examples:

```sh
gregale postgres overage get
gregale postgres overage set on
```

With overage on, databases keep running up to twice the allowance.

#### postgres overage get

Show whether databases keep running past the monthly compute allowance

`gregale postgres overage get`

Examples:

```sh
gregale postgres overage get
```

With overage on, databases keep running up to twice the allowance.

#### postgres overage set

Turn compute overage on or off (on: databases run up to twice the allowance)

`gregale postgres overage set [on|off]`

Examples:

```sh
gregale postgres overage set on
```

With overage on, databases keep running up to twice the allowance.

### postgres compute-policy

Durably switch between idle suspension and always-on compute

#### postgres compute-policy set

Durably switch between idle suspension and always-on compute

`gregale postgres compute-policy set --scale-to-zero <BOOL> --request-id <UUID> <database>`

| Flag | Meaning | |
|---|---|---|
| `--scale-to-zero <BOOL>` | true for idle suspension, false for always-on | required; one of `true` · `false` |
| `--request-id <UUID>` | stable request UUID; reuse after uncertain responses | required |

#### postgres compute-policy status

Read compute policy change progress

`gregale postgres compute-policy status <database> <request_uuid>`

### postgres suspend-timeout

Set how long an idle scale-to-zero database stays up (1m-1h)

`gregale postgres suspend-timeout <set> <database> <duration|default>`

Examples:

```sh
gregale postgres suspend-timeout set orders-db 2m
gregale postgres suspend-timeout set orders-db default
```

#### postgres suspend-timeout set

Set how long an idle scale-to-zero database stays up (1m-1h)

`gregale postgres suspend-timeout set <database> <duration|default>`

Examples:

```sh
gregale postgres suspend-timeout set orders-db 2m
gregale postgres suspend-timeout set orders-db default
```

### postgres app-wake

Start a scale-to-zero database when an app bound to it wakes (on/off)

`gregale postgres app-wake <set> <database> <on|off>`

Examples:

```sh
gregale postgres app-wake set orders-db on
gregale postgres app-wake set orders-db off
```

#### postgres app-wake set

Start a scale-to-zero database when an app bound to it wakes (on/off)

`gregale postgres app-wake set <database> <on|off>`

Examples:

```sh
gregale postgres app-wake set orders-db on
gregale postgres app-wake set orders-db off
```

### postgres resize

Durably resize compute; clients may disconnect

`gregale postgres resize [status] --class <CLASS> --request-id <UUID> <database>`

| Flag | Meaning | |
|---|---|---|
| `--class <CLASS>` | target service class | required; one of `development` · `burstable` · `production` |
| `--request-id <UUID>` | stable request UUID; reuse after uncertain responses | required |

#### postgres resize status

Read compute resize progress

`gregale postgres resize status <database> <request_uuid>`

### postgres drill

run · status · list · check · policy · plan · schedule

#### postgres drill run

Restore and check a temporary PostgreSQL copy

`gregale postgres drill run --point-in-time <TIMESTAMP> [--expect-table <SCHEMA.TABLE>] [--checks <FILE>] [--run-id <UUID>] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--point-in-time <TIMESTAMP>` | RFC3339 restore timestamp | required |
| `--expect-table <SCHEMA.TABLE>` | check that this table can be read on the copy |  |
| `--checks <FILE>` | JSON file with named row checks |  |
| `--run-id <UUID>` | stable run UUID to reuse after an uncertain response |  |
| `--wait` | wait for the check and cleanup to finish |  |
| `--timeout <DURATION>` | with --wait, how long to wait (default 10m) |  |
| `--poll-interval <DURATION>` | with --wait, time between status reads (default 2s) |  |

Examples:

```sh
gregale postgres drill run orders --point-in-time 2026-11-26T09:00:00Z --expect-table public.orders --wait --json
gregale postgres drill run orders --point-in-time 2026-11-26T09:00:00Z --checks ./postgres-recovery-checks.json --wait --json
```

Uses a short-lived branch allowance and runs a read-only SQL check on the copy. The run continues if you stop waiting.

Reuse the run ID with the same restore point and checks to retry safely.

#### postgres drill status

Read PostgreSQL restore drill progress

`gregale postgres drill status <database> <run_id>`

#### postgres drill list

List restore drill attempts, newest recorded first

`gregale postgres drill list [--limit <N>] [--cursor <UUID>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size from 1 to 100 (default 20) |  |
| `--cursor <UUID>` | next_cursor from the previous page for this database |  |

Examples:

```sh
gregale postgres drill list orders --json
```

#### postgres drill check

Check restore drill freshness for CI

`gregale postgres drill check [--max-age <DURATION>] [--require-scheduled-checks] [--schedule-revision <UUID>] [--verification-receipt <FILE>] [--policy <FILE>] [<database>]`

| Flag | Meaning | |
|---|---|---|
| `--max-age <DURATION>` | maximum age for one database&#39;s successful SQL check, such as 7d |  |
| `--require-scheduled-checks` | require passing row checks from the current schedule |  |
| `--schedule-revision <UUID>` | require scheduled evidence for this reviewed revision |  |
| `--verification-receipt <FILE>` | pin the live check to a passing schedule verification receipt |  |
| `--policy <FILE>` | check all databases in a versioned restore drill policy |  |

Examples:

```sh
gregale postgres drill check orders --max-age 7d --json
gregale postgres drill check orders --max-age 48h --require-scheduled-checks --json
gregale postgres drill check orders --max-age 48h --require-scheduled-checks --schedule-revision $REVIEWED_REVISION --json
gregale postgres drill check orders --max-age 48h --verification-receipt ./orders-verification.json --json
gregale postgres drill check --policy ./recovery-gate.json --json
```

Use DATABASE --max-age for a single database or --policy FILE for a reviewed database list.

Reads recorded evidence and leaves the databases idle.

Exits 0 when every requested check passes and 1 when the gate is blocked.

#### postgres drill policy

Plan and verify a restore drill release policy

`gregale postgres drill policy <plan|verify>`

##### postgres drill policy plan

Draft a restore drill policy from the destination&#39;s PostgreSQL bindings

`gregale postgres drill policy plan --project <SLUG> --env <NAME> --max-age <DURATION> [--pin-bindings]`

| Flag | Meaning | |
|---|---|---|
| `--project <SLUG>` | project slug | required |
| `--env <NAME>` | registered destination environment | required |
| `--max-age <DURATION>` | freshness limit to put in the draft policy, such as 48h | required |
| `--pin-bindings` | require the same environment and bindings when CI checks the policy |  |

Examples:

```sh
gregale --org commerce postgres drill policy plan --project shop --env production --max-age 48h --json
gregale --org commerce postgres drill policy plan --project shop --env production --max-age 48h --pin-bindings --json
```

Reads destination bindings and schedules. The JSON policy field is a draft for review.

Exits 1 when inventory or schedules need attention.

##### postgres drill policy verify

Verify the reviewed schedules and save each policy receipt

`gregale postgres drill policy verify --plan <FILE> --policy <FILE> [--max-new-drills <N>] [--concurrency <N>] [--request-key <SHA256>] [--recover] [--dry-run] [--timeout <DURATION>] [--poll-interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--plan <FILE>` | reviewed restore drill policy plan JSON | required |
| `--policy <FILE>` | reviewed restore drill policy JSON | required |
| `--max-new-drills <N>` | maximum admissions to attempt, including unresolved requests (default 32) |  |
| `--concurrency <N>` | maximum concurrent verifications from 1 to 8 (default 1) |  |
| `--request-key <SHA256>` | lowercase SHA-256 key for stable admission identities |  |
| `--recover` | recover reviewed runs without submitting admissions |  |
| `--dry-run` | preview verification decisions and admission needs |  |
| `--timeout <DURATION>` | wait deadline per drill and cleanup (default 10m) |  |
| `--poll-interval <DURATION>` | time between run status reads (default 2s) |  |

Examples:

```sh
gregale --org commerce postgres drill policy verify --plan restore-drill-plan.json --policy recovery-gate.json --max-new-drills 2 --json
```

Rerun the same command to resume interrupted verifications from the saved receipt files.

Use --concurrency to overlap waits while sharing one admission cap and reporting in policy order.

Use --recover with the original --request-key to recover runs when receipt files are missing.

Preflight with --dry-run reads current evidence without admitting drills or writing receipts. Exit 0 means the projected work fits the admission cap and has no known blockers.

Exits 0 when every receipt is ready and 1 when any verification needs attention.

#### postgres drill plan

Preview restore drill eligibility and branch capacity

`gregale postgres drill plan [--point-in-time <RFC3339>] [--expect-table <SCHEMA.TABLE>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--point-in-time <RFC3339>` | restore point to validate (defaults to a suggested point) |  |
| `--expect-table <SCHEMA.TABLE>` | table the future drill should check |  |

Examples:

```sh
gregale postgres drill plan orders --expect-table public.orders --json
```

Reads provider and catalog metadata and leaves the database idle.

Read status and command_args to act on the plan.

#### postgres drill schedule

Schedule recurring PostgreSQL restore drills

`gregale postgres drill schedule <run|plan|setup|verify|set|update|status|disable>`

##### postgres drill schedule run

Run the active restore drill schedule immediately

`gregale postgres drill schedule run [--schedule-revision <UUID>] [--request-id <UUID>] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--schedule-revision <UUID>` | require this active schedule revision |  |
| `--request-id <UUID>` | reuse this UUID after an uncertain request |  |
| `--wait` | wait for the check and cleanup to finish |  |
| `--timeout <DURATION>` | with --wait, how long to wait (default 10m) |  |
| `--poll-interval <DURATION>` | with --wait, time between status reads (default 2s) |  |

Examples:

```sh
gregale postgres drill schedule run orders --wait --json
```

Runs the saved checks and preserves the next recurring slot. Reuse the request ID to read the same run.

##### postgres drill schedule plan

Plan a first restore drill schedule with strict row checks

`gregale postgres drill schedule plan --every <DURATION> --max-age <DURATION> --checks <FILE> [--expect-table <SCHEMA.TABLE>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--every <DURATION>` | cadence from 1h to 30d | required |
| `--max-age <DURATION>` | maximum age for strict recovery evidence | required |
| `--checks <FILE>` | JSON file with named row checks | required |
| `--expect-table <SCHEMA.TABLE>` | table each drill should check |  |

Examples:

```sh
gregale postgres drill schedule plan orders --every 24h --max-age 48h --checks ./postgres-recovery-checks.json --json
```

Reads restore readiness and branch capacity and validates the manifest locally. A ready plan gives the steps to create the schedule, run it, and check strict recovery evidence.

##### postgres drill schedule setup

Create a first restore drill schedule and verify strict recovery evidence

`gregale postgres drill schedule setup [--every <DURATION>] --max-age <DURATION> [--checks <FILE>] [--expect-table <SCHEMA.TABLE>] [--schedule-revision <UUID>] [--request-id <UUID>] [--receipt-out <FILE>] [--timeout <DURATION>] [--poll-interval <DURATION>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--every <DURATION>` | cadence from 1h to 30d for a new schedule |  |
| `--max-age <DURATION>` | maximum age for strict recovery evidence | required |
| `--checks <FILE>` | JSON file with named row checks for a new schedule |  |
| `--expect-table <SCHEMA.TABLE>` | table each drill should check |  |
| `--schedule-revision <UUID>` | resume the setup for this schedule revision |  |
| `--request-id <UUID>` | resume with the original run request UUID |  |
| `--receipt-out <FILE>` | save checkpoints to a new local JSON file |  |
| `--timeout <DURATION>` | wait deadline for the drill and cleanup (default 10m) |  |
| `--poll-interval <DURATION>` | time between run status reads (default 2s) |  |

Examples:

```sh
gregale postgres drill schedule setup orders --every 24h --max-age 48h --checks ./postgres-recovery-checks.json --receipt-out ./orders-drill-setup.json --json
```

Use --every and --checks to create a first schedule, or resume with both --schedule-revision and --request-id from the receipt. The command needs postgres:manage and waits for copy cleanup and fresh passing evidence on the selected revision.

##### postgres drill schedule verify

Verify fresh recovery evidence for a reviewed restore drill schedule

`gregale postgres drill schedule verify --schedule-revision <UUID> --max-age <DURATION> [--request-id <UUID>] [--run-id <UUID>] [--receipt-out <FILE>] [--timeout <DURATION>] [--poll-interval <DURATION>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--schedule-revision <UUID>` | verify this reviewed schedule revision | required |
| `--max-age <DURATION>` | maximum age for strict recovery evidence | required |
| `--request-id <UUID>` | resume a drill admission with its original request UUID |  |
| `--run-id <UUID>` | resume waiting for this scheduled run UUID |  |
| `--receipt-out <FILE>` | save verification checkpoints to a new local JSON file |  |
| `--timeout <DURATION>` | wait deadline for the drill and cleanup (default 10m) |  |
| `--poll-interval <DURATION>` | time between run status reads (default 2s) |  |

Examples:

```sh
gregale postgres drill schedule verify orders --schedule-revision $REVIEWED_REVISION --max-age 48h --receipt-out ./orders-verification.json --json
```

Reuse fresh evidence after cleanup, wait for a matching run, or use a regular postgres:manage credential to start one. Resume with the original request ID or the run ID from the receipt.

##### postgres drill schedule set

Enable or update the restore drill schedule

`gregale postgres drill schedule set --every <DURATION> [--expect-table <SCHEMA.TABLE>] [--checks <FILE>] [--create-only] <database>`

| Flag | Meaning | |
|---|---|---|
| `--every <DURATION>` | cadence from 1h to 30d, such as 24h or 7d | required |
| `--expect-table <SCHEMA.TABLE>` | table each drill should check |  |
| `--checks <FILE>` | JSON file with named row checks |  |
| `--create-only` | return a conflict if a schedule already exists |  |

Examples:

```sh
gregale postgres drill schedule set orders --every 24h --expect-table public.orders
gregale postgres drill schedule set orders --every 24h --checks ./postgres-recovery-checks.json
```

##### postgres drill schedule update

Preview or apply a partial restore drill schedule update

`gregale postgres drill schedule update [--every <DURATION>] [--checks <FILE>] [--clear-checks] [--dry-run] [--schedule-revision <UUID>] [--review-digest <SHA256>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--every <DURATION>` | new cadence from 1h to 30d |  |
| `--checks <FILE>` | JSON file with replacement named row checks |  |
| `--clear-checks` | explicitly remove the saved row checks |  |
| `--dry-run` | preview the changes |  |
| `--schedule-revision <UUID>` | revision from the preview, required when applying |  |
| `--review-digest <SHA256>` | digest from the preview, required when replacing checks |  |

Examples:

```sh
gregale postgres drill schedule update orders --every 12h --dry-run --json
gregale postgres drill schedule update orders --checks ./postgres-recovery-checks.json --dry-run --json
```

A cadence edit preserves saved row checks and the expected table. Use the preview&#39;s apply arguments to update exactly the revision and row checks you reviewed.

##### postgres drill schedule status

Read schedule, pending blockers and passing evidence

`gregale postgres drill schedule status <database>`

Examples:

```sh
gregale postgres drill schedule status orders --json
```

##### postgres drill schedule disable

Stop scheduling new restore drills

`gregale postgres drill schedule disable <database>`

### postgres incident

Triage a PostgreSQL incident from recorded evidence

`gregale postgres incident [get] [--app <SLUG>] [--env <SCOPE>] [--since <DURATION>] [--promotion <ID>] [--live-pressure] [--lock-details] [--follow] [--interval <DURATION>] [--timeout <DURATION>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | exact app binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--since <DURATION>` | lookback such as 30m or 2h (default 30m) |  |
| `--promotion <ID>` | compare queries around a verified promotion UUID or latest for the serving release |  |
| `--live-pressure` | sample connections and lock waits from the running native primary |  |
| `--lock-details` | show sampled waiters grouped by blocker and include live pressure |  |
| `--follow` | watch changes in live lock waits and blocker chains (also --watch) |  |
| `--interval <DURATION>` | watch poll interval from 1s to 1m (default 5s) |  |
| `--timeout <DURATION>` | watch duration up to 30m (default 2m) |  |

Examples:

```sh
gregale postgres incident get orders --app checkout --since 30m --json
gregale postgres incident get orders --app checkout --env production --promotion latest --json
gregale postgres incident get orders --app checkout --env production --live-pressure --json
gregale postgres incident get orders --app checkout --env production --lock-details --json
gregale postgres incident get orders --app checkout --env production --follow --interval 5s --timeout 2m --json
```

Combines scoped serving release metadata, provider health, recorded wakes, connection budget and app-wide retained PostgreSQL spans.

Live pressure and lock details require account-wide PostgreSQL read access.

Reads evidence without waking the database. A successful read exits 0 and reports the assessment in status.

Watch implies lock details and streams JSON Lines with --json. It stops when the database parks or the timeout elapses.

#### postgres incident get

Triage a PostgreSQL incident from recorded evidence

`gregale postgres incident get [--app <SLUG>] [--env <SCOPE>] [--since <DURATION>] [--promotion <ID>] [--live-pressure] [--lock-details] [--follow] [--interval <DURATION>] [--timeout <DURATION>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | exact app binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--since <DURATION>` | lookback such as 30m or 2h (default 30m) |  |
| `--promotion <ID>` | compare queries around a verified promotion UUID or latest for the serving release |  |
| `--live-pressure` | sample connections and lock waits from the running native primary |  |
| `--lock-details` | show sampled waiters grouped by blocker and include live pressure |  |
| `--follow` | watch changes in live lock waits and blocker chains (also --watch) |  |
| `--interval <DURATION>` | watch poll interval from 1s to 1m (default 5s) |  |
| `--timeout <DURATION>` | watch duration up to 30m (default 2m) |  |

Examples:

```sh
gregale postgres incident get orders --app checkout --since 30m --json
gregale postgres incident get orders --app checkout --env production --promotion latest --json
gregale postgres incident get orders --app checkout --env production --live-pressure --json
gregale postgres incident get orders --app checkout --env production --lock-details --json
gregale postgres incident get orders --app checkout --env production --follow --interval 5s --timeout 2m --json
```

Combines scoped serving release metadata, provider health, recorded wakes, connection budget and app-wide retained PostgreSQL spans.

Live pressure and lock details require account-wide PostgreSQL read access.

Reads evidence without waking the database. A successful read exits 0 and reports the assessment in status.

Watch implies lock details and streams JSON Lines with --json. It stops when the database parks or the timeout elapses.

### postgres migration

Check, run and inspect PostgreSQL migration rehearsals

#### postgres migration check

Check committed PostgreSQL rehearsal inputs locally

`gregale postgres migration check --base-ref <REF> [--head-ref <REF>] [--app <SLUG>] [--root <DIR>]`

| Flag | Meaning | |
|---|---|---|
| `--base-ref <REF>` | local Git ref for the deployed base commit | required |
| `--head-ref <REF>` | local Git ref for the candidate commit (default HEAD) |  |
| `--app <SLUG>` | app slug to include in the report |  |
| `--root <DIR>` | app source directory relative to the Git repository root (default .) |  |

Examples:

```sh
gregale postgres migration check --app checkout --base-ref origin/main --head-ref HEAD --json
```

Reads the two local commits without executing SQL or contacting Gregale. Exits 0 for ready or skipped and 1 for blocked. JSON findings include a reason code, next action and file path when applicable.

The traffic_setup field explains workload activation for the selected commits.

#### postgres migration init

Set up PostgreSQL rehearsal files using a ready migration binding

`gregale postgres migration init --app <SLUG> [--root <DIR>] [--database <REF>] [--seed-file <FILE>] [--smoke-file <FILE>] [--traffic-read-file <FILE>] [--traffic-write-file <FILE>] [--dry-run] [--apply]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app with the default migration binding | required |
| `--root <DIR>` | app source directory relative to the Git repository root (default .) |  |
| `--database <REF>` | bound database name or ID |  |
| `--seed-file <FILE>` | local SQL file with synthetic fixtures |  |
| `--smoke-file <FILE>` | local SQL file with an app-specific boolean assertion |  |
| `--traffic-read-file <FILE>` | local SQL file with one SELECT for the traffic rehearsal |  |
| `--traffic-write-file <FILE>` | local SQL file with one INSERT, UPDATE, or DELETE for the traffic rehearsal |  |
| `--dry-run` | preview the setup (default) |  |
| `--apply` | create the planned files in the checkout |  |

Examples:

```sh
gregale postgres migration init --app checkout --root apps/checkout --dry-run --json
gregale postgres migration init --app checkout --root apps/checkout --traffic-read-file read.sql --traffic-write-file write.sql --dry-run --json
```

Requires postgres:read and access to the app. Apply creates missing files and reuses matching existing files. The JSON plan lists file actions and any missing inputs.

Supply both traffic SQL files to prepare the optional workload configuration.

#### postgres migration replay

Run a committed PostgreSQL migration locally

`gregale postgres migration replay --base-ref <REF> [--head-ref <REF>] [--root <DIR>] --major <N> [--require-traffic-pass] [--workload <NAME>]`

| Flag | Meaning | |
|---|---|---|
| `--base-ref <REF>` | local Git ref for the deployed base commit | required |
| `--head-ref <REF>` | local Git ref for the candidate commit (default HEAD) |  |
| `--root <DIR>` | app source directory relative to the Git repository root (default .) |  |
| `--major <N>` | PostgreSQL major version of the source database (15 through 18) | required |
| `--require-traffic-pass` | require a passing synthetic traffic budget |  |
| `--workload <NAME>` | replay only this named base workload |  |

Examples:

```sh
gregale postgres migration replay --root apps/checkout --base-ref origin/main --head-ref HEAD --major 16 --json
```

Uses a fresh local Docker database with synthetic fixtures. Runs the ordered migrations and both smoke assertions without Gregale credentials.

With --require-traffic-pass, use the workload and limits in the base commit. Missing overlap gives insufficient_evidence.

JSON includes the exact commits, execution phase, failure code and next action. Exits 0 for passed or skipped, 1 for failed, blocked or insufficient evidence, and 130 when interrupted.

#### postgres migration run

Start a managed PostgreSQL migration rehearsal (preview)

`gregale postgres migration run --app <SLUG> --plan <FILE> [--wait] [--wait-timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app that owns the migration binding | required |
| `--plan <FILE>` | SQL rehearsal plan with an explicit attempt ID | required |
| `--wait` | wait for the verdict and exit 1 if the rehearsal fails |  |
| `--wait-timeout <DURATION>` | maximum wait with --wait (default 76m) |  |

Examples:

```sh
gregale postgres migration run --app checkout --plan rehearsal.json --wait --json
```

#### postgres migration status

Read PostgreSQL migration rehearsal status

`gregale postgres migration status [--app <SLUG>] [--pr <NUMBER>] [--report <FILE>] [--repo <OWNER/REPO>] [--base-sha <SHA>] [--head-sha <SHA>] [--require-pass] [--require-traffic-pass] [--require-writer-pass] [--writer-migration <PATH>] [--wait] [--timeout <DURATION>] [run-id]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app that owns the managed rehearsal |  |
| `--pr <NUMBER>` | read the current managed rehearsal for a GitHub pull request |  |
| `--report <FILE>` | read a downloaded or locally generated report.json |  |
| `--repo <OWNER/REPO>` | GitHub repository used to download the report (defaults to the current repository) |  |
| `--base-sha <SHA>` | expected full base commit SHA (paired with --head-sha) |  |
| `--head-sha <SHA>` | expected full candidate commit SHA (paired with --base-sha) |  |
| `--require-pass` | exit 1 unless retained evidence passes for the exact PR commit pair |  |
| `--require-traffic-pass` | require passing smoke checks and a passing traffic budget for the exact PR commit pair |  |
| `--require-writer-pass` | require passing staged writer evidence for the selected migration and exact commits |  |
| `--writer-migration <PATH>` | repository-relative migration file required by --require-writer-pass |  |
| `--wait` | poll pending PR evidence with a required gate |  |
| `--timeout <DURATION>` | maximum wait with --wait (default 5m) |  |

Examples:

```sh
gregale postgres migration status --app checkout --pr 42 --json
gregale postgres migration status --app checkout --pr 42 --base-sha "$BASE_SHA" --head-sha "$HEAD_SHA" --require-pass --wait --timeout 5m --json
gregale postgres migration status 123456.1 --repo acme/orders --json
```

Use --app and --pr together without a run ID to read the current commit pair. Use --app with a run ID for managed evidence, RUN.ATTEMPT for GitHub artifacts, or --report for a local report.

A successful read exits 0 by default. For CI, --require-pass needs --app, --pr, --base-sha and --head-sha. JSON includes readiness.passed, readiness.status and readiness.code.

With --wait, poll only while readiness is pending. A timeout exits 3 and JSON includes wait.code=rehearsal_wait_timeout alongside the last observed status.

Use --require-writer-pass with --writer-migration PATH and both expected SHAs. Combine with --require-traffic-pass to require both gates.

#### postgres migration suggest

Preview a concurrent index fix or staged column change

`gregale postgres migration suggest --base-ref <REF> --file <PATH> [--head-ref <REF>] [--root <DIR>] [--runner-transaction-mode <MODE>] [--verify] [--workload <NAME>] [--major <N>] [--writer-case <NAME>]`

| Flag | Meaning | |
|---|---|---|
| `--base-ref <REF>` | local Git ref for the deployed base commit | required |
| `--file <PATH>` | repository-relative candidate migration file | required |
| `--head-ref <REF>` | local Git ref for the candidate commit (default HEAD) |  |
| `--root <DIR>` | app source directory relative to the Git repository root (default .) |  |
| `--runner-transaction-mode <MODE>` | how the deployment runner executes the selected migration | one of `transactional` · `nontransactional` |
| `--verify` | rehearse the preview on fresh local PostgreSQL databases |  |
| `--workload <NAME>` | named base workload to verify |  |
| `--major <N>` | PostgreSQL major of the source database, required for verification |  |
| `--writer-case <NAME>` | verify only this named staged writer case |  |

Examples:

```sh
gregale postgres migration suggest --root apps/checkout --base-ref origin/main --file apps/checkout/migrations/042.sql --runner-transaction-mode nontransactional --json
gregale postgres migration suggest --root apps/checkout --base-ref origin/main --file apps/checkout/migrations/043.sql --json
```

A concurrent index draft needs an explicit nontransactional runner mode. Previews read the committed SQL.

Verification requires the source PostgreSQL major. Traffic verification requires a workload in the base commit. A staged preview rehearses the expansion and bounded backfill.

Verify configured staged writer cases after backfill. Use --writer-case to rerun one case.

### postgres backup

List first-backup issues for reviewed project backup schedules

#### postgres backup schedule

List first-backup issues for reviewed project backup schedules

`gregale postgres backup schedule <issues>`

##### postgres backup schedule issues

List first-backup issues for reviewed project backup schedules

`gregale postgres backup schedule issues --project <SLUG> [--limit <COUNT>] [--cursor <CURSOR>] [--diagnose]`

| Flag | Meaning | |
|---|---|---|
| `--project <SLUG>` | project slug | required |
| `--limit <COUNT>` | maximum candidates per page (default 10, maximum 20) |  |
| `--cursor <CURSOR>` | next cursor from the previous page |  |
| `--diagnose` | include pending diagnostics and terminal follow-ups |  |

Examples:

```sh
gregale postgres backup schedule issues --project shop --diagnose --json
```

### postgres recovery

Review PostgreSQL recovery evidence across databases

#### postgres recovery ci

Check a linked recovery and manage GitHub Actions access

`gregale postgres recovery ci <plan|create|run|bind|status|revoke|check|report>`

##### postgres recovery ci plan

Check the binding and reviewed GitHub workflow before dispatch

`gregale postgres recovery ci plan --record <FILE> [--job <ID>] [--dispatch-plan] [--mcp-url <URL>] [--token-env <ENV>] <binding-id>`

| Flag | Meaning | |
|---|---|---|
| `--record <FILE>` | saved version 1 PostgreSQL recovery release record JSON | required |
| `--job <ID>` | GitHub Actions job ID to inspect when the workflow has multiple recovery checks |  |
| `--dispatch-plan` | verify the current branch and prepare workflow_dispatch inputs |  |
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the originating MCP OAuth access token |  |

Examples:

```sh
gregale postgres recovery ci plan BINDING_ID --record release-record.json --json
gregale postgres recovery ci plan BINDING_ID --record release-record.json --dispatch-plan --json
```

##### postgres recovery ci create

Save a short-lived read-only credential for an exact recovery

`gregale postgres recovery ci create --record <FILE> --out <FILE> [--mcp-url <URL>] [--token-env <ENV>]`

| Flag | Meaning | |
|---|---|---|
| `--record <FILE>` | saved version 1 PostgreSQL recovery release record JSON | required |
| `--out <FILE>` | new owner-only recovery credential file | required |
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the original MCP OAuth access token |  |

Examples:

```sh
gregale postgres recovery ci create --record release-record.json --out recovery-credential.json --json
```

##### postgres recovery ci run

Dispatch the verified recovery workflow and return its GitHub run

`gregale postgres recovery ci run --record <FILE> [--job <ID>] [--mcp-url <URL>] [--token-env <ENV>] [--wait-for-run <DURATION>] [--receipt-out <FILE>] --yes <binding-id>`

| Flag | Meaning | |
|---|---|---|
| `--record <FILE>` | saved version 1 PostgreSQL recovery release record JSON | required |
| `--job <ID>` | GitHub Actions job ID to inspect when the workflow has multiple recovery checks |  |
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the originating MCP OAuth access token |  |
| `--wait-for-run <DURATION>` | wait for the submitted GitHub run and its verified report (default 0) |  |
| `--receipt-out <FILE>` | save the dispatch receipt to a new file before waiting |  |
| `--yes` | confirm dispatch of the verified GitHub workflow | required |

Examples:

```sh
gregale postgres recovery ci run BINDING_ID --record release-record.json --yes --json
gregale postgres recovery ci run BINDING_ID --record release-record.json --yes --wait-for-run 5m --receipt-out recovery-run.json --json
```

##### postgres recovery ci bind

Bind a saved release record to a reviewed GitHub workflow

`gregale postgres recovery ci bind --record <FILE> --project <SLUG> --repository <OWNER/REPO> --workflow <FILE> --ref <REF> --event <EVENT> [--github-environment <NAME>] [--repository-owner-id <ID>] [--repository-id <ID>] [--mcp-url <URL>] [--token-env <ENV>] [--yes]`

| Flag | Meaning | |
|---|---|---|
| `--record <FILE>` | saved PostgreSQL recovery release record | required |
| `--project <SLUG>` | project slug from the original promotion plan | required |
| `--repository <OWNER/REPO>` | GitHub repository | required |
| `--workflow <FILE>` | workflow filename under .github/workflows | required |
| `--ref <REF>` | exact GitHub branch ref such as refs/heads/main | required |
| `--event <EVENT>` | GitHub event (push, workflow_dispatch, or schedule) | required |
| `--github-environment <NAME>` | require this GitHub Actions environment |  |
| `--repository-owner-id <ID>` | GitHub owner ID, supplied with --repository-id to skip lookup |  |
| `--repository-id <ID>` | GitHub repository ID, supplied with --repository-owner-id to skip lookup |  |
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the original MCP OAuth access token (defaults to GREG_MCP_ACCESS_TOKEN) |  |
| `--yes` | authorize the exact record and workflow (required in scripts) |  |

Examples:

```sh
gregale postgres recovery ci bind --record release-record.json --project shop --repository example-org/shop --workflow release.yml --ref refs/heads/main --event workflow_dispatch --yes --json
```

##### postgres recovery ci status

Show a recovery binding&#39;s workflow, state and next step

`gregale postgres recovery ci status [--mcp-url <URL>] [--token-env <ENV>] <binding-id>`

| Flag | Meaning | |
|---|---|---|
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the originating MCP OAuth access token |  |

Examples:

```sh
gregale postgres recovery ci status BINDING_ID --json
```

##### postgres recovery ci revoke

Withdraw a recovery binding and its issued credentials

`gregale postgres recovery ci revoke [--mcp-url <URL>] [--token-env <ENV>] [--yes] <binding-id>`

| Flag | Meaning | |
|---|---|---|
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the originating MCP OAuth access token |  |
| `--yes` | confirm revocation of the exact binding (required in scripts) |  |

Examples:

```sh
gregale postgres recovery ci revoke BINDING_ID --yes --json
```

##### postgres recovery ci check

Read the live promotion decision for a saved recovery record

`gregale postgres recovery ci check --record <FILE> --project <SLUG> [--mcp-url <URL>] [--token-env <ENV>] [--credential-file <FILE>] [--wait <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--record <FILE>` | saved version 1 PostgreSQL recovery release record JSON | required |
| `--project <SLUG>` | project slug from the original promotion plan | required |
| `--mcp-url <URL>` | management MCP endpoint (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the MCP access token (defaults to GREG_MCP_ACCESS_TOKEN) |  |
| `--credential-file <FILE>` | read-only recovery credential file from issue-credential |  |
| `--wait <DURATION>` | maximum polling time including the first read (0 to 3m, default 0) |  |

Examples:

```sh
gregale postgres recovery ci check --record release-record.json --project shop --json
gregale postgres recovery ci check --record release-record.json --project shop --wait 90s --json
```

##### postgres recovery ci report

Read a verified recovery check report from a GitHub run attempt

`gregale postgres recovery ci report [--repo <OWNER/REPO>] [--run <ID>] [--receipt <FILE>] --record <FILE> [--attempt <N>] [--workflow <FILE>] [--artifact <NAME>] [--refresh] [--project <SLUG>] [--mcp-url <URL>] [--token-env <ENV>] [--credential-file <FILE>] [--wait-for-run <DURATION>] [--wait <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--repo <OWNER/REPO>` | GitHub repository (required with --run without a receipt) |  |
| `--run <ID>` | GitHub workflow run ID (required with --repo without a receipt) |  |
| `--receipt <FILE>` | saved dispatch receipt (selects repository, run, and workflow) |  |
| `--record <FILE>` | saved version 1 PostgreSQL recovery release record JSON | required |
| `--attempt <N>` | exact run attempt (defaults to the receipt attempt or the latest attempt) |  |
| `--workflow <FILE>` | expected workflow filename under .github/workflows |  |
| `--artifact <NAME>` | exact artifact name (defaults to the run and attempt scoped name) |  |
| `--refresh` | read the current recovery handoff through management MCP |  |
| `--project <SLUG>` | project slug for refresh (defaults to the verified Action report) |  |
| `--mcp-url <URL>` | management MCP endpoint for refresh (defaults to GREG_MCP_URL or the active profile) |  |
| `--token-env <ENV>` | environment variable holding the MCP access token for refresh |  |
| `--credential-file <FILE>` | read-only recovery credential file for refresh |  |
| `--wait-for-run <DURATION>` | wait for the verified GitHub attempt and report artifact (default 0) |  |
| `--wait <DURATION>` | maximum live polling time after GitHub verification (0 to 3m, requires --refresh) |  |

Examples:

```sh
gregale postgres recovery ci report --repo example-org/shop --run RUN_ID --record release-record.json --json
gregale postgres recovery ci report --receipt recovery-run.json --record release-record.json --wait-for-run 5m --json
gregale postgres recovery ci report --repo example-org/shop --run RUN_ID --record release-record.json --refresh --wait 90s --json
```

#### postgres recovery export

Build a CI release record for an admitted recovery and its promotion

`gregale postgres recovery export --promotion-file <FILE> --recovery-file <FILE> --commit <SHA>`

| Flag | Meaning | |
|---|---|---|
| `--promotion-file <FILE>` | saved MCP environment promotion plan JSON | required |
| `--recovery-file <FILE>` | admitted linked recovery status JSON | required |
| `--commit <SHA>` | full reviewed commit SHA | required |

Examples:

```sh
gregale postgres recovery export --promotion-file original-promotion.json --recovery-file linked-recovery.json --commit SHA --json
```

#### postgres recovery status

Read recovery status for one database or the fleet

`gregale postgres recovery status [--max-age <DURATION>] [--app <SLUG>] [--env <SCOPE>] [--rehearsal-max-age <DURATION>] [database]`

| Flag | Meaning | |
|---|---|---|
| `--max-age <DURATION>` | maximum age of a passing restore check (default 7d) |  |
| `--app <SLUG>` | app slug for the rehearsal view |  |
| `--env <SCOPE>` | app environment (defaults to the linked environment or default) (also --scope) |  |
| `--rehearsal-max-age <DURATION>` | maximum age of a passing app rehearsal (default 24h) |  |

Examples:

```sh
gregale --org commerce postgres recovery status --json
gregale postgres recovery status orders --json
gregale postgres recovery status orders --app checkout --env staging --rehearsal-max-age 24h --json
```

#### postgres recovery alerts

Configure PostgreSQL recovery email and inspect alert history

`gregale postgres recovery alerts <set|status|disable>`

##### postgres recovery alerts set

Enable or update recovery alerts

`gregale postgres recovery alerts set [--max-age <DURATION>] [--blocked-for <DURATION>] [--backup-grace <DURATION|off>] [--require-scheduled-checks] <database>`

| Flag | Meaning | |
|---|---|---|
| `--max-age <DURATION>` | maximum evidence age (default 7d) |  |
| `--blocked-for <DURATION>` | schedule blocker grace period (default 30m) |  |
| `--backup-grace <DURATION|off>` | portable backup alert grace period, or off to disable |  |
| `--require-scheduled-checks` | require passing row checks from the current schedule |  |

Examples:

```sh
gregale postgres recovery alerts set orders --max-age 7d --blocked-for 30m
gregale postgres recovery alerts set orders --max-age 48h --require-scheduled-checks
```

##### postgres recovery alerts status

Read the policy and recent recovery alerts

`gregale postgres recovery alerts status <database>`

##### postgres recovery alerts disable

Disable recovery alert monitoring

`gregale postgres recovery alerts disable <database>`

### postgres rehearsal

Rehearse HTTP app recovery on a temporary PostgreSQL copy

#### postgres rehearsal switch

Preview a restore switch at the rehearsed point

`gregale postgres rehearsal switch <plan>`

##### postgres rehearsal switch plan

Preview a restore switch at the rehearsed point

`gregale postgres rehearsal switch plan [--app <SLUG>] [--env <SCOPE>] --name <NAME> <run-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--name <NAME>` | name for the restored database | required |

Save the --json output, review it, then apply with gregale postgres restore --plan FILE --yes.

#### postgres rehearsal probe

Compare the reviewed probe with one live application response

`gregale postgres rehearsal probe <verify>`

##### postgres rehearsal probe verify

Compare the reviewed probe with one live application response

`gregale postgres rehearsal probe verify --plan <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--plan <FILE>` | reviewed rehearsal plan JSON file | required |

Sends one authorized GET that can wake the app. The result is advisory for the restore rehearsal.

#### postgres rehearsal plan

Review the serving release, restore point and binding

`gregale postgres rehearsal plan [--app <SLUG>] [--env <SCOPE>] --point-in-time <RFC3339|latest> [--path <PATH>] [--expect-sha256 <SHA256>] [--expect-body-file <FILE>] [--probe-from <SOURCE>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--point-in-time <RFC3339|latest>` | exact RFC3339 restore point or latest | required |
| `--path <PATH>` | app-relative GET path for the database-backed check |  |
| `--expect-sha256 <SHA256>` | SHA-256 of the expected response body |  |
| `--expect-body-file <FILE>` | hash a local file containing the exact expected response body |  |
| `--probe-from <SOURCE>` | reuse a completed passing rehearsal&#39;s HTTP check by run ID or last-passing |  |

Read-only preflight. Save the JSON output to approve a hosted run.

#### postgres rehearsal run

Start a hosted rehearsal from a reviewed plan

`gregale postgres rehearsal run --plan <FILE> [--run-id <UUID>] --yes [--wait] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--plan <FILE>` | reviewed rehearsal plan JSON file | required |
| `--run-id <UUID>` | reuse a specific rehearsal UUID for retries |  |
| `--yes` | approve the temporary restore and isolated app | required |
| `--wait` | wait for the HTTP verdict and cleanup |  |
| `--timeout <DURATION>` | maximum wait after submission with --wait (default 25m) |  |

#### postgres rehearsal status

Read the HTTP verdict and cleanup status

`gregale postgres rehearsal status [--app <SLUG>] [--wait] [--timeout <DURATION>] <run-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--wait` | wait for the HTTP verdict and cleanup |  |
| `--timeout <DURATION>` | maximum wait with --wait (default 25m) |  |

#### postgres rehearsal check

Check current app recovery rehearsal evidence

`gregale postgres rehearsal check [--app <SLUG>] [--env <SCOPE>] --max-age <DURATION> <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | binding environment scope (defaults to the linked environment or default) (also --scope) |  |
| `--max-age <DURATION>` | maximum age of the successful HTTP check | required |

### postgres switch

Verify a restore switch and read its recorded results

#### postgres switch verify

Check the restored binding and run the rehearsed app probe

`gregale postgres switch verify [--app <SLUG>] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] <switch-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--wait` | wait for the switch to complete before verifying |  |
| `--timeout <DURATION>` | maximum wait for the switch (default 1h, with --wait) |  |
| `--poll-interval <DURATION>` | delay between status reads (default 2s, with --wait) |  |

Examples:

```sh
gregale postgres switch verify SWITCH_ID --app checkout --json
gregale postgres switch verify SWITCH_ID --app checkout --wait --timeout 20m --json
```

Sends one authorized GET after the switch completes. Requires deploy access and postgres:read.

With --wait, reads the switch status until it completes. An interrupted wait returns the switch ID and last observed phase.

The switch phase and application verification outcome are reported separately.

#### postgres switch status

Read the switch, latest verification attempt, and last pass

`gregale postgres switch status [--app <SLUG>] <switch-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |

Examples:

```sh
gregale postgres switch status SWITCH_ID --app checkout --json
```

Reads saved evidence from the control plane. Requires app read access and postgres:read.

#### postgres switch check

Require a fresh passing verification for a completed restore switch

`gregale postgres switch check [--app <SLUG>] --max-age <DURATION> [--require-current] <switch-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--max-age <DURATION>` | maximum age of the latest passing probe | required |
| `--require-current` | require the verified release and restored database binding to still match |  |

Examples:

```sh
gregale postgres switch check SWITCH_ID --app checkout --max-age 30m --json
gregale postgres switch check SWITCH_ID --app checkout --max-age 30m --require-current --json
```

Evaluates saved evidence with the control-plane clock and requires app read access and postgres:read.

With --require-current, also reads the current environment, release and binding metadata.

Exits 0 for a fresh pass or 1 for a blocked gate.

### postgres schema

Save a PostgreSQL schema baseline and check for drift

#### postgres schema capture

Save the public schema of a bound PostgreSQL database

`gregale postgres schema capture [--app <SLUG>] [--env <SCOPE>] --out <FILE> <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | exact binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--out <FILE>` | new file for the PostgreSQL schema baseline | required |

Examples:

```sh
gregale postgres schema capture orders --app checkout --env production --out approved-schema.json
```

#### postgres schema generate

Save reviewed PostgreSQL schema digests for promotion preflight

`gregale postgres schema generate --out <FILE> <snapshot-file...>`

| Flag | Meaning | |
|---|---|---|
| `--out <FILE>` | new file for the promotion schema manifest | required |

Examples:

```sh
gregale postgres schema generate approved-schema.json --out postgres-schema.json
```

#### postgres schema check

Compare the live public schema against a saved baseline

`gregale postgres schema check [--app <SLUG>] [--env <SCOPE>] --baseline <FILE> <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | exact binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--baseline <FILE>` | saved PostgreSQL schema baseline JSON | required |

Examples:

```sh
gregale postgres schema check orders --app checkout --env production --baseline approved-schema.json --json
```

Exits 0 for match, 1 for drift, or 2 for unknown when the check cannot be verified.

#### postgres schema compare

Compare manifest databases against their approved schema snapshots

`gregale postgres schema compare --manifest <FILE> [--candidate-dir <DIR>] <snapshot-file...>`

| Flag | Meaning | |
|---|---|---|
| `--manifest <FILE>` | reviewed destination PostgreSQL schema manifest | required |
| `--candidate-dir <DIR>` | new private directory for a review bundle when every database is verified and drift is found |  |

Examples:

```sh
gregale postgres schema compare --manifest postgres-schema.json approved-schemas/*.json --json
```

Exits 0 when all databases match, 1 when drift is found and all checks complete, or 2 when any check cannot be verified. Confirmed drift stays in the report when other checks fail.

With --candidate-dir, exit 1 includes a published candidate for review. A failed bundle write exits 2 and includes the comparison findings.

#### postgres schema review

Verify a PostgreSQL schema candidate and review its changes offline

`gregale postgres schema review --manifest <FILE> [--expected-candidate-sha256 <SHA256>] [--proposed-manifest <FILE>] [--handoff-out <DIR>] [--handoff <DIR>] [--expected-handoff-sha256 <SHA256>] <candidate-dir> <approved-snapshot...>`

| Flag | Meaning | |
|---|---|---|
| `--manifest <FILE>` | current approved PostgreSQL schema manifest | required |
| `--expected-candidate-sha256 <SHA256>` | candidate manifest fingerprint recorded at generation |  |
| `--proposed-manifest <FILE>` | proposed manifest to verify against the pinned candidate |  |
| `--handoff-out <DIR>` | new directory for the verified private review handoff |  |
| `--handoff <DIR>` | private review handoff directory, used in place of positional evidence |  |
| `--expected-handoff-sha256 <SHA256>` | checksum of handoff.json supplied by the trusted reviewer |  |

Examples:

```sh
gregale postgres schema review schema-candidate --manifest postgres-schema.json approved-schemas/*.json --handoff-out schema-handoff --json
gregale postgres schema review --handoff schema-handoff --expected-handoff-sha256 SHA256 --manifest base-schema.json --proposed-manifest head-schema.json --json
```

Exits 0 when the candidate is ready for human review or 2 when the evidence cannot be verified. The command reads local files and recomputes the object changes.

Pin the evidence with --expected-candidate-sha256 for a proposed manifest, or supply --handoff and --expected-handoff-sha256.

With --handoff-out, the JSON result includes the private directory and the checksum to pass through the trusted review job.

#### postgres schema verify

Verify a release commit&#39;s PostgreSQL manifest against a baseline

`gregale postgres schema verify --review-report <FILE> --release-commit <SHA> --manifest <PATH> --out <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--review-report <FILE>` | trusted successful PostgreSQL baseline PR check report | required |
| `--release-commit <SHA>` | exact release commit in the local repository | required |
| `--manifest <PATH>` | repository-relative path to the release digest manifest | required |
| `--out <FILE>` | new file for the verified release manifest | required |

Examples:

```sh
gregale postgres schema verify --review-report review.json --release-commit SHA --manifest postgres-schema.json --out verified-schema.json --json
```

Reads local Git objects offline. Success writes the exact commit&#39;s manifest for live environment preflight.

#### postgres schema adopt

Save a reviewed PostgreSQL schema candidate as a new baseline

`gregale postgres schema adopt --manifest <FILE> --expected-candidate-sha256 <SHA256> --out <DIR> <candidate-dir> <approved-snapshot...>`

| Flag | Meaning | |
|---|---|---|
| `--manifest <FILE>` | current approved PostgreSQL schema manifest | required |
| `--expected-candidate-sha256 <SHA256>` | candidate manifest fingerprint confirmed during review | required |
| `--out <DIR>` | new directory for the adopted baseline | required |

Examples:

```sh
gregale postgres schema adopt schema-candidate --manifest postgres-schema.json approved-schemas/*.json --expected-candidate-sha256 SHA256 --out approved-v2 --json
```

Verifies local files and writes the adopted manifest, private snapshots, and adoption receipt to a new directory. Exits 0 after publication or 2 when blocked.

#### postgres schema handoff

Transfer private schema review evidence through GitHub Actions

`gregale postgres schema handoff <prepare|fetch>`

##### postgres schema handoff prepare

Write the trusted GitHub artifact receipt after a review upload

`gregale postgres schema handoff prepare --artifact-id <ID> --handoff-sha256 <SHA256> --out <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--artifact-id <ID>` | exact artifact ID returned by the GitHub upload step | required |
| `--handoff-sha256 <SHA256>` | handoff checksum from the trusted schema review | required |
| `--out <FILE>` | new file for the trusted artifact receipt | required |

Run this in the trusted GitHub Actions review job after uploading the private handoff. Pass its receipt through a trusted output independently of the archive.

##### postgres schema handoff fetch

Fetch and verify the exact private schema review artifact

`gregale postgres schema handoff fetch --receipt <FILE> --out <DIR>`

| Flag | Meaning | |
|---|---|---|
| `--receipt <FILE>` | trusted artifact receipt from the review job | required |
| `--out <DIR>` | new private directory for the verified schema handoff | required |

Examples:

```sh
gregale postgres schema handoff fetch --receipt schema-artifact.json --out received-handoff --json
```

Uses the GitHub CLI to read the exact run attempt and artifact. The JSON report includes the inputs for the PostgreSQL baseline check Action.

### postgres list

List managed PostgreSQL databases

`gregale postgres list [--selector|-l <SELECTOR>]`

| Flag | Meaning | |
|---|---|---|
| `--selector|-l <SELECTOR>` | only databases whose labels match (preview) |  |

### postgres capabilities

Show plan and region PostgreSQL feature support

`gregale postgres capabilities [--region <REGION>]`

| Flag | Meaning | |
|---|---|---|
| `--region <REGION>` | region (defaults to configured region) |  |

Examples:

```sh
gregale postgres capabilities --json
```

### postgres usage

Show monthly managed PostgreSQL usage and guardrail state

### postgres create

Create a managed PostgreSQL database

`gregale postgres create [--region <REGION>] [--postgres-major <N>] [--class <CLASS>] [--availability <MODE>] [--scale-to-zero] [--storage-bytes <N>] [--restore-window-seconds <N>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--region <REGION>` | region (default: the platform default) |  |
| `--postgres-major <N>` | PostgreSQL major version |  |
| `--class <CLASS>` | service class | one of `development` · `burstable` · `production` |
| `--availability <MODE>` | availability mode | one of `single_zone` · `high_availability` |
| `--scale-to-zero` | suspend compute when idle |  |
| `--storage-bytes <N>` | storage limit in bytes |  |
| `--restore-window-seconds <N>` | point-in-time restore window |  |

Examples:

```sh
gregale postgres create orders --class development --scale-to-zero
```

### postgres get

Show one managed PostgreSQL database

`gregale postgres get <database>`

Shows restore bounds, provider lineage verification, the latest drill attempt and the last successful check.

### postgres doctor

Diagnose database health, app credential delivery and releases

`gregale postgres doctor [--app <SLUG>] [--scope <SCOPE>] [--env <KEY>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--scope <SCOPE>` | exact binding and release scope (defaults to the linked environment or default) |  |
| `--env <KEY>` | runtime environment key to check (default DATABASE_URL) |  |

Examples:

```sh
gregale postgres doctor orders --app checkout --scope staging --json
```

Shows the latest attempted and currently serving releases in the selected scope.

Reports restore readiness, provider lineage verification, the latest drill attempt and the last successful check.

Reads metadata and leaves sleeping databases asleep. Optional connection probes are suggested as separate commands.

Exits 1 if a check fails, is pending, or cannot be completed. JSON includes stable check codes and next actions.

### postgres capacity

Preview managed PostgreSQL connection demand

#### postgres capacity plan

Compare a proposed rollout with the database connection budget

`gregale postgres capacity plan [--app <SLUG>] [--env <SCOPE>] --extra-instances <N> --pool-max <N> <database>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to the linked app) |  |
| `--env <SCOPE>` | exact app binding scope (defaults to the linked environment or default) (also --scope) |  |
| `--extra-instances <N>` | peak additional instances, including any extra rollout overlap | required |
| `--pool-max <N>` | maximum connections per additional instance | required |

Examples:

```sh
gregale postgres capacity plan orders --app checkout --extra-instances 4 --pool-max 5 --json
```

Reads the connection budget without waking the database. A successful read exits 0 and reports within_budget, over_budget, or unknown in status.

### postgres delete

Delete a managed PostgreSQL database; it can be undone for 7 days

`gregale postgres delete [--purge] [--yes] <database>`

| Flag | Meaning | |
|---|---|---|
| `--purge` | delete at once with its restore history; cannot be undone |  |
| `--yes` | skip the typed confirmation (alias: --quiet) |  |

Examples:

```sh
gregale postgres delete orders
gregale postgres delete orders --purge
```

The database stops at once; `gregale postgres recover` brings it back until its restorable_until.

A deleted database still counts toward the plan&#39;s database limit until it is purged.

### postgres recover

Bring back a deleted managed PostgreSQL database

`gregale postgres recover <database>`

Examples:

```sh
gregale postgres recover orders
```

Works until the database&#39;s restorable_until, 7 days after the delete; a purged database is gone.

### postgres roles

Manage custom roles your logins can SET ROLE to (preview)

#### postgres roles list

List a database&#39;s custom roles

`gregale postgres roles list <database>`

#### postgres roles create

Create or replace a NOLOGIN custom role

`gregale postgres roles create [--bypass-rls] [--grant-to <MODES>] [--member-of <ROLES>] [--default-for <MODES>] <database> <role>`

| Flag | Meaning | |
|---|---|---|
| `--bypass-rls` | the role bypasses row-level security (refused with Data API or Auth) |  |
| `--grant-to <MODES>` | access modes whose logins may SET ROLE to it (default migration,read_write) |  |
| `--member-of <ROLES>` | custom roles of the database it is a member of |  |
| `--default-for <MODES>` | access modes whose logins start every session as it: read_write, read_only (empty clears) |  |

Examples:

```sh
gregale postgres roles create windmill-db windmill_user
gregale postgres roles create windmill-db windmill_admin --bypass-rls --member-of windmill_user --default-for read_write
```

Gregale creates the role; no login gets admin rights. Logins switch to it with SET ROLE, which is how tools such as Windmill use their roles.

--default-for makes logins start as the role, for tools whose own connection must act as it (Windmill&#39;s windmill_admin). Poolers refuse a role set in the connection string. A login starts as at most one role.

Names are lowercase letters, digits and underscores; names starting with gregale, pg_, neon and other provider prefixes are reserved. A database holds at most 16 custom roles; Hobby and above.

#### postgres roles grant

Let more logins SET ROLE to a custom role

`gregale postgres roles grant --to <MODES> [--default] <database> <role>`

| Flag | Meaning | |
|---|---|---|
| `--to <MODES>` | access modes: migration, read_write, read_only | required |
| `--default` | logins of these access modes also start every session as it (read_write, read_only) |  |

Examples:

```sh
gregale postgres roles grant windmill-db windmill_user --to read_only
gregale postgres roles grant windmill-db windmill_admin --to read_write --default
```

#### postgres roles revoke

Stop logins of access modes from using a custom role

`gregale postgres roles revoke --from <MODES> <database> <role>`

| Flag | Meaning | |
|---|---|---|
| `--from <MODES>` | access modes: migration, read_write, read_only | required |

#### postgres roles delete

Drop a custom role; what it owns goes to the schema owner

`gregale postgres roles delete [--yes] <database> <role>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | skip the typed confirmation |  |

### postgres activity

Show what kept a database awake: starts, causes and what to do

`gregale postgres activity [--since <PERIOD>] <database>`

| Flag | Meaning | |
|---|---|---|
| `--since <PERIOD>` | period: a duration such as 24h or 7d, or an RFC 3339 time (default 24h) |  |

Examples:

```sh
gregale postgres activity orders-db
gregale postgres activity orders-db --since 7d
```

Causes are best guesses from timing: wake-with-app, a cron, a request, an app connecting at start, a running app, or a client outside Gregale. Starts are kept 30 days.

### postgres restore

Restore a database to a new database

`gregale postgres restore [--name <NAME>] [--point-in-time <TIMESTAMP>] [--switch <APP>] [--dry-run] [--plan-hash <HASH>] [--plan <FILE>] [--rehearsal-run <UUID>] [--env <SCOPE>] [--yes] [--no-wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [database]`

| Flag | Meaning | |
|---|---|---|
| `--name <NAME>` | name for the restored database when creating a copy |  |
| `--point-in-time <TIMESTAMP>` | RFC3339 restore timestamp |  |
| `--switch <APP>` | move this app to the copy, keeping its code |  |
| `--dry-run` | with --switch: preview the database switch without starting it |  |
| `--plan-hash <HASH>` | with --switch: apply the reviewed preview |  |
| `--plan <FILE>` | apply a saved rehearsal restore-switch preview with --yes |  |
| `--rehearsal-run <UUID>` | with --switch: use this app rehearsal in the review |  |
| `--env <SCOPE>` | with --switch: environment whose bindings move |  |
| `--yes` | approve the saved plan or switch without prompting |  |
| `--no-wait` | return once the switch starts |  |
| `--timeout <DURATION>` | wait deadline for a switch |  |
| `--poll-interval <DURATION>` | poll interval for a switch |  |

Examples:

```sh
gregale postgres restore orders --name orders-before-import --point-in-time 2026-10-30T09:00:00Z
gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api
gregale postgres restore --plan switch.json --yes --json
```

To create a copy directly at a timestamp, supply DATABASE, --name, and --point-in-time.

With --switch the app moves to the copy without changing its code: it stops serving while it is fenced and drained, then cold starts on the copy.

Writes after the restore point stay only in the source database, which keeps every write.

Save the JSON from rehearsal switch plan, then apply it with --plan FILE --yes.

Follow or cancel the switch with `gregale release rollback status &lt;app&gt; &lt;switch-id&gt;`.

### postgres branch

Make, list and delete copy-on-write branches of a database

Examples:

```sh
gregale postgres branch orders pr-42 --ttl 2h
gregale postgres attach pr-42 my-api-pr-42 --env DATABASE_URL
gregale postgres branch delete orders pr-42 --yes
```

A branch is a restore: a new database that shares its source&#39;s storage until written to. `gregale postgres branch &lt;database&gt; &lt;name&gt;` is `branch create`.

It counts toward the plan&#39;s database limit like any restore, and may take the one restore slot past it.

With --ttl the branch&#39;s bindings are revoked and it is purged when the TTL ends; the source is never touched.

#### postgres branch create

Branch a database from its latest point or a chosen time

`gregale postgres branch create [--since <live|TIMESTAMP>] [--ttl <DURATION>] <database> <name>`

| Flag | Meaning | |
|---|---|---|
| `--since <live|TIMESTAMP>` | live (default) or an RFC3339 time inside the source&#39;s restore range (also --from) |  |
| `--ttl <DURATION>` | purge the branch this long after it is created, from 5m to 30d (e.g. 2h, 7d) |  |

#### postgres branch list

List a database&#39;s branches

`gregale postgres branch list <database>`

#### postgres branch delete

Purge a branch; refuses databases that are not its branches

`gregale postgres branch delete [--yes] <database> <name>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | skip the typed confirmation (alias: --quiet) |  |

### postgres bindings

Manage app database bindings

#### postgres bindings list

List a database&#39;s bindings

`gregale postgres bindings list <database>`

#### postgres bindings create

Bind a database to an app by app ID (attach takes slugs)

`gregale postgres bindings create --app <APP_ID> --env <SCOPE> --environment-key <KEY> [--access <MODE>] <database_id>`

| Flag | Meaning | |
|---|---|---|
| `--app <APP_ID>` | app ID | required |
| `--env <SCOPE>` | environment scope (also --scope) | required |
| `--environment-key <KEY>` | environment variable name | required |
| `--access <MODE>` | credential access | one of `read_write` · `read_only` · `migration` · `data_api` · `session` |

#### postgres bindings get

Show one binding

`gregale postgres bindings get <id>`

#### postgres bindings delete

Delete a binding

`gregale postgres bindings delete <id>`

#### postgres bindings rotate

Rotate a binding, optionally waiting for the old credential

`gregale postgres bindings rotate [--wait] [--wait-timeout <DURATION>] [--poll-interval <DURATION>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | wait for the previous credential to retire |  |
| `--wait-timeout <DURATION>` | maximum time to wait for rotation (default 15m) |  |
| `--poll-interval <DURATION>` | status polling interval while waiting (default 1s) |  |

Examples:

```sh
gregale postgres bindings rotate BINDING_ID --wait
```

Waits until the previous credential retires.

### postgres attach

Attach a database to an app

`gregale postgres attach [--scope <SCOPE>] [--env <KEY>] [--access <MODE>] <database> <app>`

| Flag | Meaning | |
|---|---|---|
| `--scope <SCOPE>` | environment scope (defaults to linked project environment, otherwise default) |  |
| `--env <KEY>` | connection environment variable |  |
| `--access <MODE>` | credential access | one of `read_write` · `read_only` · `migration` · `data_api` · `session` |

Examples:

```sh
gregale postgres attach orders my-api --env DATABASE_URL --access read_write
```

### postgres query

Run one SQL query and print rows; read-only by default

`gregale postgres query [--file <PATH>] [--write] [--read-only] [--max-rows <N>] [--timeout <D>] [--app <SLUG>] [--env <KEY>] [--access <MODE>] [--wait-timeout <D>] <database> [<query>]`

| Flag | Meaning | |
|---|---|---|
| `--file <PATH>` | read the query from PATH, or - for stdin |  |
| `--write` | allow writes and several statements (commits) |  |
| `--read-only` | refuse writes (the default) |  |
| `--max-rows <N>` | rows kept per result, 1..10000 (default 500) |  |
| `--timeout <D>` | statement timeout (default 30s) |  |
| `--app <SLUG>` | bound app whose credentials to use (default: the best ready binding) |  |
| `--env <KEY>` | binding environment key |  |
| `--access <MODE>` | binding access (default prefers read_only for reads, read_write for --write) | one of `read_only` · `session` · `read_write` · `migration` |
| `--wait-timeout <D>` | maximum time to wait for each task VM to start |  |

Examples:

```sh
gregale postgres sql orders "select status, count(*) from orders group by 1"
gregale postgres sql orders --file audit.sql --json
gregale postgres sql orders --write "update orders set status = 'void' where id = 42"
```

Uses the same tunnel as `postgres connect` (credentials never print) and needs no local psql.

Needs interactive sessions; where they are off, run schema changes in release.command with a --access migration binding, or one-off SQL with `gregale app exec &lt;app&gt; -- psql &#34;$DATABASE_URL&#34; -c &#39;&lt;sql&gt;&#39;`.

Read-only by default: one statement in a READ ONLY transaction that is always rolled back, on a read_only binding when there is one.

--write runs the text as a script on a writable binding; it commits. To try a destructive change first, run it on a copy-on-write branch: `gregale postgres branch &lt;database&gt; &lt;name&gt; --ttl 2h`.

--json prints typed rows: numbers, booleans and json stay typed; NULL is null; other values are PostgreSQL text.


## redis

Create and bind Redis-compatible caches (Valkey)

`gregale redis [<subcommand>]`

### redis exec

Send one Redis command to a cache through a bound app

`gregale redis exec [--app <APP>] [--wait-timeout <DURATION>] <name> <command> [arg...]`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | bound app the command runs through (defaults to the only bound app) |  |
| `--wait-timeout <DURATION>` | how long to wait for the reply (default 5m) |  |

Examples:

```sh
gregale redis exec sessions PING
gregale redis exec sessions --app web LRANGE queue 0 -1
```

The command runs in a short task VM of the bound app and reaches the cache over its private address, so it obeys the same binding and command rules as the app.

One command per call; commands that stream (SUBSCRIBE, MONITOR) are refused. Put `--` before a command whose first word starts with a dash.

### redis list

List Redis-compatible caches

### redis create

Create a Redis-compatible cache

`gregale redis create [--memory <MB>] [--eviction-policy <POLICY>] [--idle-timeout <SECONDS>] [--no-wait] <name>`

| Flag | Meaning | |
|---|---|---|
| `--memory <MB>` | data size in MB, a multiple of 32 up to 512 (default 128) |  |
| `--eviction-policy <POLICY>` | what to evict when full (default allkeys-lru) | one of `allkeys-lru` · `allkeys-lfu` · `allkeys-random` · `volatile-lru` · `volatile-lfu` · `volatile-random` · `volatile-ttl` · `noeviction` |
| `--idle-timeout <SECONDS>` | seconds without traffic before the cache parks (default 900) |  |
| `--no-wait` | return once the cache is created, without waiting until it is live |  |

Examples:

```sh
gregale redis create sessions --memory 128
```

### redis get

Show one Redis-compatible cache

`gregale redis get <name>`

### redis bind

Let an app call the cache and set its connection URL

`gregale redis bind [--app <APP>] [--env <KEY>] [--environment <ENV>] [--replace] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | app that receives the URL (defaults to the linked app) |  |
| `--env <KEY>` | environment variable (default REDIS_URL) |  |
| `--environment <ENV>` | project environment the binding serves (default production); only its deployments may connect |  |
| `--replace` | replace a variable of that name the app already has |  |

Examples:

```sh
gregale redis bind sessions --app web
gregale redis bind sessions-staging --app web --environment staging
```

### redis unbind

Stop an app from calling the cache

`gregale redis unbind [--app <APP>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | app that loses access (defaults to the linked app) |  |

Examples:

```sh
gregale redis unbind sessions --app web
```

The app&#39;s connection variable stays set; unset it with `gregale env unset`.

### redis resize

Change a cache&#39;s size, eviction policy or idle timeout; data is kept

`gregale redis resize [--memory <MB>] [--eviction-policy <POLICY>] [--evict] [--idle-timeout <SECONDS>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--memory <MB>` | new data size in MB |  |
| `--eviction-policy <POLICY>` | new eviction policy | one of `allkeys-lru` · `allkeys-lfu` · `allkeys-random` · `volatile-lru` · `volatile-lfu` · `volatile-random` · `volatile-ttl` · `noeviction` |
| `--evict` | allow shrinking below the data the cache holds |  |
| `--idle-timeout <SECONDS>` | new seconds without traffic before the cache parks; needs no new VM |  |

Examples:

```sh
gregale redis resize sessions --memory 256
gregale redis resize sessions --idle-timeout 3600
```

### redis connect

Open an interactive Redis client on a cache through a bound app

`gregale redis connect [--app <APP>] [--env <ENV>] [--read-only] [--port <N>] [--address <A>] [--proxy] [--wait-timeout <D>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <APP>` | bound app that carries the session (default: the first bound for the environment) |  |
| `--env <ENV>` | environment whose binding to use (default production) (also --environment) |  |
| `--read-only` | allow read commands only; keys without deploy:write always get this |  |
| `--port <N>` | local port (default: a free port) |  |
| `--address <A>` | local address to listen on (default 127.0.0.1) |  |
| `--proxy` | keep the tunnel open for another client instead of starting one |  |
| `--wait-timeout <D>` | maximum time to wait for the session VM to start |  |

Examples:

```sh
gregale redis connect sessions
gregale redis connect sessions --read-only --env staging
gregale redis connect sessions --proxy --port 6380
```

Runs valkey-cli or redis-cli against a local tunnel through a session VM of the bound app; without either it opens its own prompt. Arguments after -- go to the client, or are sent as one command by the prompt.

No password is involved: the cache admits the bound app&#39;s session VM. A read-only session is enforced by the cache proxy, so no client can write through it.

Needs interactive sessions; the session VM is billed as a task of the bound app.

### redis export

Write a cache&#39;s keys to an RDB file

`gregale redis export [--output <FILE>] [--app <APP>] [--env <ENV>] [--wait-timeout <D>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--output <FILE>` | file to write (default standard output, never a terminal) |  |
| `--app <APP>` | bound app that carries the session (default: the first bound for the environment) |  |
| `--env <ENV>` | environment whose binding to use (default production) (also --environment) |  |
| `--wait-timeout <D>` | maximum time to wait for the session VM to start |  |

Examples:

```sh
gregale redis export sessions --output sessions.rdb
gregale redis export sessions --env staging > staging.rdb
```

Reads every key with SCAN, DUMP and PTTL through a session of a bound app, like redis connect, and writes a standard RDB file that Redis, Valkey and `gregale redis import` load.

The cache keeps serving. Each key is copied whole, but keys written while the export runs may be missing or newer: stop writers for an exact copy.

Uses a read-only session where those are on.

### redis import

Load an RDB file into a cache

`gregale redis import [--merge] [--replace] [--yes] [--app <APP>] [--env <ENV>] [--wait-timeout <D>] <name> <file|->`

| Flag | Meaning | |
|---|---|---|
| `--merge` | keep the cache&#39;s keys and overwrite those the file holds |  |
| `--replace` | empty the cache first (asks you to type its name) |  |
| `--yes` | skip the typed confirmation of --replace |  |
| `--app <APP>` | bound app that carries the session (default: the first bound for the environment) |  |
| `--env <ENV>` | environment whose binding to use (default production) (also --environment) |  |
| `--wait-timeout <D>` | maximum time to wait for the session VM to start |  |

Examples:

```sh
gregale redis import sessions sessions.rdb
gregale redis import sessions dump.rdb --merge
gregale redis import sessions dump.rdb --replace --yes
```

Loads each key with RESTORE through a session of a bound app. Without --merge or --replace a cache that holds keys is refused.

Reads RDB files of Redis up to 7.2 and of Valkey; keys of database 0 only. Keys whose expiry has passed are skipped, and function libraries are not loaded.

A damaged file, or one in an RDB version the cache cannot read, is refused before anything changes. A key the cache refuses (out of memory) stops the import; the keys already loaded stay, and the command says how many. With --replace from standard input, pass --yes.

### redis update

Move a cache to the current Valkey release; its data is kept

`gregale redis update <name>`

### redis restart

Restart a Redis-compatible cache; its data is kept

`gregale redis restart <name>`

### redis delete

Delete a Redis-compatible cache and its data

`gregale redis delete [--yes] <name>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | skip the typed confirmation |  |


## bucket

Manage object storage buckets

`gregale bucket [<subcommand>]`

### bucket multipart

Inspect owned multipart upload sessions and parts

#### bucket multipart get

Inspect a multipart session returned by an upload

`gregale bucket multipart get <app> <bucket-id> <upload-id>`

#### bucket multipart cancel

Abort an unfinished multipart session, freeing the bucket it holds

`gregale bucket multipart cancel <app> <bucket-id> <upload-id>`

#### bucket multipart list

List multipart sessions

`gregale bucket multipart list [--limit <N>] [--cursor <ID>] <app> <bucket-id>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size (1..1000) |  |
| `--cursor <ID>` | next page cursor |  |

#### bucket multipart parts

List uploaded multipart parts

`gregale bucket multipart parts [--limit <N>] [--part-number-marker <N>] <app> <bucket-id> <upload-id>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size (1..1000) |  |
| `--part-number-marker <N>` | last part from the previous page |  |

### bucket deletion

Create or inspect durable object deletions

#### bucket deletion create

Delete current data or an owned version; retry with the same UUID

`gregale bucket deletion create <app> <bucket-id> <key> <request-uuid> [version-id|null]`

#### bucket deletion get

Show a persisted deletion receipt

`gregale bucket deletion get <app> <bucket-id> <request-id>`

### bucket inventory

Start, inspect or cancel a fenced capacity inventory

#### bucket inventory get

Show reconciliation progress and reclaimed capacity

`gregale bucket inventory get <app> <bucket-id> <job-id>`

#### bucket inventory start

Pause writes and request capacity reconciliation

`gregale bucket inventory start <app> <bucket-id>`

#### bucket inventory cancel

Cancel reconciliation and resume writes

`gregale bucket inventory cancel <app> <bucket-id> <job-id>`

### bucket sync

Compare a local directory with a bucket

#### bucket sync check

Check whether a saved pull plan is ready

`gregale bucket sync check <plan.json> [--resume] [--publish-only] [--check-destination] [--check-space] [--min-free-bytes <SIZE>]`

| Flag | Meaning | |
|---|---|---|
| `--resume` | verify completed files before checking pending downloads |  |
| `--publish-only` | preview offline publication of verified staged downloads |  |
| `--check-destination` | check pending restore paths for local conflicts |  |
| `--check-space` | check destination paths and estimate available filesystem space |  |
| `--min-free-bytes <SIZE>` | check that this much filesystem space remains after restores |  |

#### bucket sync recovery

review · apply · rollback · status · prune

`gregale bucket sync recovery <review|apply|rollback|status|prune>`

##### bucket sync recovery review

Review staged recovery candidates offline

`gregale bucket sync recovery review <plan.json> --receipt <PATH> [--directory <PATH>] --candidates <PATH> [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--receipt <PATH>` | check candidates against an exported restore receipt | required |
| `--directory <PATH>` | inspect a copied restore directory |  |
| `--candidates <PATH>` | directory containing staged recovery candidates | required |
| `--out <PATH>` | save a new recovery review |  |

##### bucket sync recovery apply

Apply reviewed recovery candidates and preserve displaced files

`gregale bucket sync recovery apply <plan.json> --confirm --receipt <PATH> --review <PATH> --backup-directory <PATH> [--resume]`

| Flag | Meaning | |
|---|---|---|
| `--confirm` | apply the reviewed recovery candidates | required |
| `--receipt <PATH>` | verify replacements against an exported restore receipt | required |
| `--review <PATH>` | apply a saved recovery review | required |
| `--backup-directory <PATH>` | keep displaced files in a separate backup directory | required |
| `--resume` | continue the saved recovery apply run |  |

##### bucket sync recovery rollback

Roll back completed recovery replacements and preserve displaced files

`gregale bucket sync recovery rollback <plan.json> --confirm --receipt <PATH> --review <PATH> --backup-directory <PATH> --preserve-directory <PATH> [--resume]`

| Flag | Meaning | |
|---|---|---|
| `--confirm` | roll back completed reviewed replacements | required |
| `--receipt <PATH>` | check installed files against the original restore receipt | required |
| `--review <PATH>` | use the saved recovery review from apply-review | required |
| `--backup-directory <PATH>` | read the original files saved by apply-review | required |
| `--preserve-directory <PATH>` | keep displaced replacements in a separate directory | required |
| `--resume` | continue the saved recovery rollback run |  |

##### bucket sync recovery status

Inspect recovery journals and verify files offline

`gregale bucket sync recovery status <plan.json> --receipt <PATH> --review <PATH> --backup-directory <PATH> [--preserve-directory <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--receipt <PATH>` | check files against the original restore receipt | required |
| `--review <PATH>` | inspect the saved recovery review | required |
| `--backup-directory <PATH>` | inspect the backup directory used by apply-review | required |
| `--preserve-directory <PATH>` | also inspect the rollback-review run for this directory |  |

##### bucket sync recovery prune

Preview or remove redundant completed recovery staging links

`gregale bucket sync recovery prune <plan.json> --receipt <PATH> --review <PATH> --backup-directory <PATH> [--preserve-directory <PATH>] [--confirm]`

| Flag | Meaning | |
|---|---|---|
| `--receipt <PATH>` | check files against the original restore receipt | required |
| `--review <PATH>` | inspect the saved recovery review | required |
| `--backup-directory <PATH>` | check the backup directory used by apply-review | required |
| `--preserve-directory <PATH>` | also check the rollback-review run for this directory |  |
| `--confirm` | remove verified redundant staging links |  |

#### bucket sync plan

Preview changes for a directory transfer

`gregale bucket sync plan <app> <bucket-id> <directory> [--direction <DIRECTION>] [--prefix <PREFIX>] [--as-of <TIME>] [--verify] [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--direction <DIRECTION>` | sync direction (default push) | one of `push` · `pull` |
| `--prefix <PREFIX>` | object key prefix |  |
| `--as-of <TIME>` | restore retained versions at an RFC 3339 cutoff |  |
| `--verify` | compare equal-size files using remote SHA-256 metadata |  |
| `--out <PATH>` | save a new plan for apply |  |

#### bucket sync diff

Compare two saved pull plans offline

`gregale bucket sync diff <before.json> <after.json>`

#### bucket sync apply

Apply reviewed transfers from a saved plan

`gregale bucket sync apply <plan.json> --confirm [--plan-sha256 <SHA256>] [--resume] [--publish-only] [--repair-missing] [--receipt <PATH>] [--directory <PATH>] [--stage-changed <PATH>] [--parallel <N>] [--max-staging-bytes <SIZE>] [--min-free-bytes <SIZE>] [--stream-multipart] [--progress <MODE>]`

| Flag | Meaning | |
|---|---|---|
| `--confirm` | apply the reviewed sync plan | required |
| `--plan-sha256 <SHA256>` | require the reviewed plan&#39;s SHA-256 digest |  |
| `--resume` | continue the saved sync run |  |
| `--publish-only` | publish verified staged downloads offline |  |
| `--repair-missing` | restore missing downloads using a checkpoint or receipt |  |
| `--receipt <PATH>` | use an exported restore receipt |  |
| `--directory <PATH>` | inspect a copied restore directory with --receipt |  |
| `--stage-changed <PATH>` | stage verified replacements for changed files in a separate directory |  |
| `--parallel <N>` | transfer up to N files at once (1 to 16, default 1) |  |
| `--max-staging-bytes <SIZE>` | limit temporary transfer data, for example 8GiB |  |
| `--min-free-bytes <SIZE>` | keep this much free space during restores |  |
| `--stream-multipart` | stage one verified part at a time for multipart uploads |  |
| `--progress <MODE>` | live sync progress on stderr (off, plain or ndjson) | one of `off` · `plain` · `ndjson` |

#### bucket sync verify

Check restored files against local checkpoints or a receipt

`gregale bucket sync verify <plan.json> [--export-receipt <PATH>] [--receipt <PATH>] [--directory <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--export-receipt <PATH>` | save a new receipt after verifying the restore |  |
| `--receipt <PATH>` | verify against an exported restore receipt |  |
| `--directory <PATH>` | verify a copied restore directory with --receipt |  |

### bucket backup

Copy and verify a saved pull plan in a separate S3 bucket

#### bucket backup drill

Restore the latest offsite backup into temporary storage and record the result

`gregale bucket backup drill <run>`

##### bucket backup drill run

Restore the latest offsite backup into temporary storage and record the result

`gregale bucket backup drill run <policy> --endpoint <URL> --region <REGION> --destination <BUCKET> [--max-bytes <N>] [--scratch <DIRECTORY>] [--timeout <DURATION>] [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--max-bytes <N>` | maximum total payload bytes to restore (default 1 GiB) |  |
| `--scratch <DIRECTORY>` | directory for temporary drill files (default system temp directory) |  |
| `--timeout <DURATION>` | deadline for reading and restoring the backup (default 15m) |  |
| `--out <PATH>` | save a successful restore drill receipt to a new private file |  |

#### bucket backup recovery

apply · plan

`gregale bucket backup recovery <apply|plan>`

##### bucket backup recovery apply

Recover reviewed objects into a replacement bucket with create-only writes

`gregale bucket backup recovery apply <plan.json> --confirm --plan-sha256 <SHA256> --state <DIRECTORY> [--resume] [--scratch <DIRECTORY>] [--max-staging-bytes <N>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--confirm` | apply the reviewed recovery plan | required |
| `--plan-sha256 <SHA256>` | SHA-256 of the reviewed plan file | required |
| `--state <DIRECTORY>` | private recovery checkpoint directory | required |
| `--resume` | continue using the original recovery checkpoint directory |  |
| `--scratch <DIRECTORY>` | directory for staging one verified object at a time |  |
| `--max-staging-bytes <N>` | maximum bytes to stage for one object (default 8 GiB) |  |
| `--timeout <DURATION>` | deadline per object (default 30m) |  |

##### bucket backup recovery plan

Review recovery from a verified backup into a replacement bucket

`gregale bucket backup recovery plan <backup-id> --manifest-sha256 <SHA256> [--manifest-version-id <VERSION>] --endpoint <URL> --region <REGION> --destination <BUCKET> --target-app <APP> --target-bucket <BUCKET_ID> --out <PATH> [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--manifest-sha256 <SHA256>` | SHA-256 from the offsite backup receipt | required |
| `--manifest-version-id <VERSION>` | exact destination version from the backup receipt |  |
| `--endpoint <URL>` | offsite backup S3 HTTPS endpoint | required |
| `--region <REGION>` | offsite backup signing region | required |
| `--destination <BUCKET>` | offsite backup bucket | required |
| `--target-app <APP>` | app that owns the replacement bucket | required |
| `--target-bucket <BUCKET_ID>` | replacement Gregale bucket UUID | required |
| `--out <PATH>` | save a new private recovery plan | required |
| `--timeout <DURATION>` | deadline for inspecting the manifest and replacement bucket (default 5m) |  |

#### bucket backup retention

apply · plan · review

`gregale bucket backup retention <apply|plan|review>`

##### bucket backup retention apply

Apply a reviewed backup cleanup plan

`gregale bucket backup retention apply <plan.json> --confirm --plan-sha256 <SHA256> [--confirm-legacy-writers-stopped] [--timeout <DURATION>] [--state <DIRECTORY>]`

| Flag | Meaning | |
|---|---|---|
| `--confirm` | apply the reviewed cleanup plan | required |
| `--plan-sha256 <SHA256>` | SHA-256 of the reviewed plan file | required |
| `--confirm-legacy-writers-stopped` | confirm older backup writers have drained before migrating an existing policy |  |
| `--timeout <DURATION>` | deadline for cleanup (default 15m) |  |
| `--state <DIRECTORY>` | private directory for reusing verified manifest pages on retry |  |

##### bucket backup retention plan

Save a reviewed cleanup plan for one older backup

`gregale bucket backup retention plan <policy> --backup-id <UUID> --keep-last <N> [--keep-days <DAYS>] [--versioned] --endpoint <URL> --region <REGION> --destination <BUCKET> --out <PATH> [--timeout <DURATION>] [--state <DIRECTORY>] [--batch-runs <N>]`

| Flag | Meaning | |
|---|---|---|
| `--backup-id <UUID>` | older backup to inspect | required |
| `--keep-last <N>` | number of newest verified backups to keep | required |
| `--keep-days <DAYS>` | also keep backups captured within this many days |  |
| `--versioned` | save a review plan with exact S3 versions |  |
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--out <PATH>` | save a new private cleanup plan | required |
| `--timeout <DURATION>` | deadline for the complete inventory (default 5m) |  |
| `--state <DIRECTORY>` | private directory for resuming a guarded policy scan |  |
| `--batch-runs <N>` | maximum new runs to inspect before saving progress (requires --state) |  |

##### bucket backup retention review

Inspect older backups and shared payloads without deleting

`gregale bucket backup retention review <policy> --keep-last <N> [--keep-days <DAYS>] [--versioned] --endpoint <URL> --region <REGION> --destination <BUCKET> [--timeout <DURATION>] [--state <DIRECTORY>] [--batch-runs <N>]`

| Flag | Meaning | |
|---|---|---|
| `--keep-last <N>` | number of newest verified backups to keep | required |
| `--keep-days <DAYS>` | also keep backups captured within this many days |  |
| `--versioned` | inspect exact payload versions in a versioned backup bucket |  |
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--timeout <DURATION>` | deadline for the complete inventory (default 5m) |  |
| `--state <DIRECTORY>` | private directory for resuming a guarded policy scan |  |
| `--batch-runs <N>` | maximum new runs to inspect before saving progress (requires --state) |  |

#### bucket backup guard

Recover a backup policy guard after its owner stops

`gregale bucket backup guard <clear>`

##### bucket backup guard clear

Recover a backup policy guard after its owner stops

`gregale bucket backup guard clear <policy> --owner <UUID> --confirm-stopped --endpoint <URL> --region <REGION> --destination <BUCKET>`

| Flag | Meaning | |
|---|---|---|
| `--owner <UUID>` | observed guard owner UUID | required |
| `--confirm-stopped` | confirm the guard owner and its requests have stopped | required |
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |

#### bucket backup create

Create or resume a verified offsite backup

`gregale bucket backup create <plan.json> --endpoint <URL> --region <REGION> --destination <BUCKET> --state <DIRECTORY> [--resume] [--versioned] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--state <DIRECTORY>` | private backup checkpoint directory | required |
| `--resume` | resume with the original plan and state directory |  |
| `--versioned` | pin exact versions in a versioned backup destination |  |
| `--timeout <DURATION>` | timeout per object (default 30m) |  |

#### bucket backup restore

Restore verified objects using only the backup bucket

`gregale bucket backup restore <backup-id> <directory> --endpoint <URL> --region <REGION> --destination <BUCKET> --manifest-sha256 <SHA256> [--manifest-version-id <VERSION>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--manifest-sha256 <SHA256>` | manifest SHA-256 from backup create | required |
| `--manifest-version-id <VERSION>` | exact destination version from the backup receipt |  |
| `--timeout <DURATION>` | timeout per object (default 30m) |  |

#### bucket backup run

Back up a prefix with a durable run checkpoint

`gregale bucket backup run <policy> <app> <bucket-id> --prefix <PREFIX> --endpoint <URL> --region <REGION> --destination <BUCKET> [--run-id <UUID>] [--incremental] [--versioned] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--prefix <PREFIX>` | nonempty source key prefix | required |
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--run-id <UUID>` | stable run UUID (defaults to GREGALE_RUN_ID) |  |
| `--incremental` | reuse verified payloads from the previous backup |  |
| `--versioned` | pin exact versions in a versioned backup destination |  |
| `--timeout <DURATION>` | timeout per object (default 30m) |  |

#### bucket backup status

Check whether a policy has a fresh verified backup

`gregale bucket backup status <policy> --max-age <DURATION> [--verification-receipt <PATH>] --endpoint <URL> --region <REGION> --destination <BUCKET>`

| Flag | Meaning | |
|---|---|---|
| `--max-age <DURATION>` | maximum age of the last verified source snapshot | required |
| `--verification-receipt <PATH>` | show a saved full verification receipt |  |
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |

#### bucket backup verify

Read and verify every payload in the latest offsite backup

`gregale bucket backup verify <policy> --endpoint <URL> --region <REGION> --destination <BUCKET> [--timeout <DURATION>] [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |
| `--timeout <DURATION>` | deadline for verifying the entire snapshot (default 15m) |  |
| `--out <PATH>` | save a successful verification receipt to a new private file |  |

#### bucket backup abandon

Permanently stop an unfinished scheduled backup run

`gregale bucket backup abandon <policy> --run-id <UUID> --confirm --endpoint <URL> --region <REGION> --destination <BUCKET>`

| Flag | Meaning | |
|---|---|---|
| `--run-id <UUID>` | run UUID of the unfinished backup | required |
| `--confirm` | confirm the run can no longer resume | required |
| `--endpoint <URL>` | destination S3 HTTPS endpoint | required |
| `--region <REGION>` | destination signing region | required |
| `--destination <BUCKET>` | destination S3 bucket | required |

### bucket copy-source

Manage copy-only owned source grants

#### bucket copy-source list

List source grants for a destination credential

`gregale bucket copy-source list <app> <bucket-id> <credential-id>`

#### bucket copy-source grant

Allow copying an owned source bucket or prefix

`gregale bucket copy-source grant <app> <bucket-id> <credential-id> <source-bucket-id> [prefix]`

#### bucket copy-source revoke

Prevent new copy dispatch from a source

`gregale bucket copy-source revoke <app> <bucket-id> <credential-id> <source-bucket-id>`

### bucket usage

Account object storage observations, safety policy and billing state

### bucket list

List an app&#39;s object-storage buckets and their IDs

`gregale bucket list [<app>]`

### bucket objects

Browse a bucket&#39;s current objects

#### bucket objects list

List a page of objects

`gregale bucket objects list [--prefix <PREFIX>] [--limit <N>] [--cursor <CURSOR>] <app> <bucket-id>`

| Flag | Meaning | |
|---|---|---|
| `--prefix <PREFIX>` | key prefix |  |
| `--limit <N>` | page size (1 to 1000, default 100) |  |
| `--cursor <CURSOR>` | continuation cursor from the previous page |  |

### bucket delete

Delete an empty bucket (including retained versions)

`gregale bucket delete [--yes] <app> <bucket-id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | skip the typed confirmation (alias: --quiet) |  |

### bucket upload

Upload a file with resumable multipart transfers

`gregale bucket upload [--content-type <TYPE>] [--if-match <ETAG>] [--if-none-match <*>] [--checksum <sha256>] [--parallel <N>] [--resume <UPLOAD-ID>] [--timeout <DURATION>] <app> <bucket-id> <key> <file>`

| Flag | Meaning | |
|---|---|---|
| `--content-type <TYPE>` | object MIME type |  |
| `--if-match <ETAG>` | replace a matching object on supported buckets |  |
| `--if-none-match <*>` | create only if absent on supported buckets |  |
| `--checksum <sha256>` | verify multipart uploads using SHA-256 on supported buckets |  |
| `--parallel <N>` | upload multipart parts concurrently (1 to 16, default 1) |  |
| `--resume <UPLOAD-ID>` | resume a multipart upload from its local checkpoint |  |
| `--timeout <DURATION>` | transfer deadline (default 30m) |  |

### bucket sign

Mint a short-lived signed URL to download or upload one object

`gregale bucket sign [--method <METHOD>] [--expires <DURATION>] [--size-bytes <N>] [--content-type <TYPE>] <app> <bucket-id> <key>`

| Flag | Meaning | |
|---|---|---|
| `--method <METHOD>` | GET to download (default), PUT to upload | one of `GET` · `PUT` |
| `--expires <DURATION>` | URL lifetime, at most 15m (default 5m) |  |
| `--size-bytes <N>` | exact upload size; required with --method PUT |  |
| `--content-type <TYPE>` | upload content type |  |

Examples:

```sh
gregale bucket sign my-api 4f2c… v1/stream/segment.gz --expires 15m
gregale bucket sign my-api 4f2c… avatars/42.png --method PUT --size-bytes 18231 --content-type image/png
```

Send the URL with exactly the printed headers and no Gregale credentials; it needs no S3 SDK.

A PUT URL writes once, and each URL reserves storage when issued, so do not retry signing automatically.

### bucket download

Download an object to a file after a complete transfer

`gregale bucket download [--version-id <VERSION>] [--parallel <N>] [--resume] [--force] [--timeout <DURATION>] <app> <bucket-id> <key> <file>`

| Flag | Meaning | |
|---|---|---|
| `--version-id <VERSION>` | download this owned immutable version |  |
| `--parallel <N>` | verify and download up to N multipart parts concurrently (1-16) |  |
| `--resume` | save and resume a parallel download after interruption |  |
| `--force` | replace destination after a complete transfer |  |
| `--timeout <DURATION>` | transfer deadline (default 30m) |  |

### bucket copy

Plan and resume a verified copy between Gregale buckets

#### bucket copy plan

Review source objects and destination conflicts across placements

`gregale bucket copy plan <source-app> <source-bucket-id> --prefix <PREFIX> --target-app <APP> --target-bucket <BUCKET_ID> --out <PATH> [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--prefix <PREFIX>` | nonempty source key prefix | required |
| `--target-app <APP>` | destination app | required |
| `--target-bucket <BUCKET_ID>` | destination bucket UUID | required |
| `--out <PATH>` | save a new private copy plan | required |
| `--timeout <DURATION>` | deadline for reading and hashing the source prefix (default 30m) |  |

#### bucket copy apply

Copy reviewed objects with create-only writes

`gregale bucket copy apply <plan.json> --confirm --plan-sha256 <SHA256> --state <DIRECTORY> [--scratch <DIRECTORY>] [--max-staging-bytes <N>] [--timeout <DURATION>] [--resume]`

| Flag | Meaning | |
|---|---|---|
| `--confirm` | apply the reviewed plan | required |
| `--plan-sha256 <SHA256>` | SHA-256 of the reviewed plan file | required |
| `--state <DIRECTORY>` | private copy checkpoint directory | required |
| `--scratch <DIRECTORY>` | directory for staging one verified object at a time |  |
| `--max-staging-bytes <N>` | maximum bytes to stage for one object (default 8 GiB) |  |
| `--timeout <DURATION>` | deadline per object (default 30m) |  |
| `--resume` | continue using the original checkpoint directory |  |

### bucket writes

Inspect tracked writes and await recovery

#### bucket writes list

List pending writes or recent completed and failed receipts

`gregale bucket writes list [--status <STATUS>] [--limit <N>] [--cursor <TOKEN>] <app> <bucket-id>`

| Flag | Meaning | |
|---|---|---|
| `--status <STATUS>` | pending (default), completed, failed or all |  |
| `--limit <N>` | page size (default 50, maximum 100) |  |
| `--cursor <TOKEN>` | next page cursor |  |

#### bucket writes status

Read a tracked write receipt

`gregale bucket writes status <app> <bucket-id> <receipt-id>`

#### bucket writes wait

Poll until completed or failed; pending timeout retains the receipt

`gregale bucket writes wait [--timeout <DURATION>] [--poll-interval <DURATION>] <app> <bucket-id> <receipt-id>`

| Flag | Meaning | |
|---|---|---|
| `--timeout <DURATION>` | maximum wait (default 5m) |  |
| `--poll-interval <DURATION>` | time between reads (default 5s, minimum 1s) |  |

### bucket tags

Read, replace or clear tags on current or selected data

#### bucket tags get

Read object tags

`gregale bucket tags get <app> <bucket-id> <key> [version-id|null]`

#### bucket tags set

Replace the complete tag set

`gregale bucket tags set <app> <bucket-id> <key> <URL-encoded-tags> [version-id|null]`

#### bucket tags clear

Remove all object tags

`gregale bucket tags clear <app> <bucket-id> <key> [version-id|null]`

### bucket purge

Delete every object in a bucket or under a prefix

`gregale bucket purge [--prefix <PREFIX>] [--yes] <app> <bucket>`

| Flag | Meaning | |
|---|---|---|
| `--prefix <PREFIX>` | only delete objects whose key starts with PREFIX |  |
| `--yes` | delete; without it the command counts what would go |  |

Examples:

```sh
gregale bucket purge my-api uploads --yes
gregale bucket purge my-api uploads --prefix tmp/ --yes
```

Without --yes it counts the objects and deletes nothing.

### bucket notifications

Manage bucket event notifications

#### bucket notifications get

Read notification rules

`gregale bucket notifications get <app> <bucket-id>`

#### bucket notifications set

Replace rules from a JSON file or stdin

`gregale bucket notifications set <app> <bucket-id> <JSON-file|->`

#### bucket notifications clear

Remove notification rules

`gregale bucket notifications clear <app> <bucket-id>`


## export

Verify and compare saved JSON Lines exports offline

`gregale export [<subcommand>]`

### export verify

Check a file against its saved completion receipt

`gregale export verify --receipt <RECEIPT> <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--receipt <RECEIPT>` | saved JSON completion receipt | required |

Examples:

```sh
gregale export verify builds.jsonl --receipt builds.receipt.json
gregale --json export verify invocations.jsonl --receipt invocations.receipt.json
```

Runs offline without login. Compares SHA-256, exact bytes and JSON Lines record count; the receipt path is ignored.

Exit 0 means all three checks matched; exit 1 means mismatch or invalid input. A valid comparison prints verified true or false; invalid input reports an error without a result.

A receipt is an integrity reference, not a signature or a point-in-time API snapshot.

### export diff

Compare saved JSON Lines records by a unique key

`gregale export diff [--key <FIELD>] [--explain] [--ignore-path <POINTER>]... [--fail-on-change] <BEFORE> <AFTER>`

| Flag | Meaning | |
|---|---|---|
| `--key <FIELD>` | unique top-level string or number field (default id) |  |
| `--explain` | show changed field paths and kinds without field values |  |
| `--ignore-path <POINTER>` | ignore an exact JSON Pointer object field (repeatable) |  |
| `--fail-on-change` | exit 1 when added, removed or changed records exist |  |

Examples:

```sh
gregale export diff before.jsonl after.jsonl
gregale --json export diff before.jsonl after.jsonl --key id --fail-on-change
gregale --json export diff before.jsonl after.jsonl --explain
gregale --json export diff before.jsonl after.jsonl --ignore-path /updated_at --explain --fail-on-change
```

Runs offline. Reports sorted added, removed and changed IDs and counts without row bodies. Duplicate record keys or object fields fail before output.

Row and object-field order are ignored; array order is preserved. Numbers compare as exact decimal values without floating-point conversion.

Comparisons exit 0 unless --fail-on-change is enabled and changes exist, then exit 1 with a result. Invalid input reports an error without a result.

--explain adds JSON Pointer field paths and added/removed/changed kinds for changed IDs, without field values. Arrays and added/removed objects are reported at their parent field; the default report is unchanged.

--ignore-path excludes exact object fields from comparison and explanations, and lists sorted unique ignored_paths in the report. The selected key cannot be ignored; array elements cannot be selected. Added and removed records remain visible.


## data-api

Generate an API from a PostgreSQL schema

`gregale data-api [<subcommand>]`

### data-api advanced

Qualification, recovery, rehearsal and packaging tools

The earlier names (gregale data-api connect, ...) keep working.

#### data-api advanced rotation

Inspect credential rotation prerequisites and rollout evidence

`gregale data-api advanced rotation <check|status>`

##### data-api advanced rotation check

Check owner catalog prerequisites and current binding rollout

`gregale data-api advanced rotation check --binding <UUID> --owner-check <FILE> [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--binding <UUID>` | managed Data API binding UUID | required |
| `--owner-check <FILE>` | trusted local read-only owner preflight command configuration | required |
| `--timeout <DURATION>` | check deadline (default 2m, maximum 1h) |  |

##### data-api advanced rotation status

Inspect binding refresh and credential retirement metadata

`gregale data-api advanced rotation status --binding <UUID> [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--binding <UUID>` | managed Data API binding UUID | required |
| `--timeout <DURATION>` | check deadline (default 2m, maximum 1h) |  |

#### data-api advanced write

readiness · check

`gregale data-api advanced write <readiness|check>`

##### data-api advanced write readiness

Inspect table metadata before reviewing writes

`gregale data-api advanced write readiness --database <DATABASE> [--app <NAME>] [--binding <ID>] [--schema <SCHEMA>] --table <TABLE> --operations <OPS>`

| Flag | Meaning | |
|---|---|---|
| `--database <DATABASE>` | existing managed PostgreSQL database | required |
| `--app <NAME>` | Data API app with the selected writable binding |  |
| `--binding <ID>` | exact existing data_api binding ID |  |
| `--schema <SCHEMA>` | api for selected binding inspection |  |
| `--table <TABLE>` | table name | required |
| `--operations <OPS>` | comma-separated insert,update,delete | required |

Default mode uses a provider-managed preview identity. Selected binding mode starts a read-only app task and checks its database target and trusted TLS peer; row authorization is not tested, so it returns review_required and a nonzero exit.

##### data-api advanced write check

Check reviewed write scenarios in a disposable local database

`gregale data-api advanced write check [--directory <DIR>] [--config <FILE>] --schema <SCHEMA> --table <TABLE> --operations <OPS> --access-checks <FILE> --fixture <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--directory <DIR>` | local Data API project directory |  |
| `--config <FILE>` | local development configuration |  |
| `--schema <SCHEMA>` | local schema | required |
| `--table <TABLE>` | local table | required |
| `--operations <OPS>` | comma-separated insert,update,delete | required |
| `--access-checks <FILE>` | reviewed version 4 mutation manifest | required |
| `--fixture <FILE>` | synthetic SQL fixture | required |

Uses local migrations, synthetic fixture and configured test identities; it does not test or enable writes on the hosted database.

#### data-api advanced migration

Rehearse local database migrations

`gregale data-api advanced migration <check|explain>`

##### data-api advanced migration check

Rebuild a disposable database and report migration checks

`gregale data-api advanced migration check [--directory <DIR>] [--from-version <N>] [--fixture <FILE>] [--data-check <FILE>] --baseline <FILE> [--config <FILE>] [--output <FILE>] [--dependencies <FILE>] [--approval <FILE>] [--replay <FILE>] [--scenario <NAME>]`

| Flag | Meaning | |
|---|---|---|
| `--directory <DIR>` | Data API project directory (default .) |  |
| `--from-version <N>` | upgrade from an existing numbered migration version |  |
| `--fixture <FILE>` | SQL data fixture for the older schema (default: configured seed) |  |
| `--data-check <FILE>` | JSON manifest of post-migration SQL data assertions |  |
| `--baseline <FILE>` | read-only schema contract baseline | required |
| `--config <FILE>` | project-relative development config |  |
| `--output <FILE>` | committed types path (default: project config or client/src/database.types.ts) |  |
| `--dependencies <FILE>` | customer-declared consumer dependency manifest |  |
| `--approval <FILE>` | fingerprint-bound breaking change approvals |  |
| `--replay <FILE>` | saved request collection |  |
| `--scenario <NAME>` | one named replay scenario (requires --replay) |  |

Examples:

```sh
gregale --json data-api advanced migration preview --baseline schema.json --replay data-api.requests.json
```

Reports API, types, client and replay checks.

##### data-api advanced migration explain

Generate reviewable client migration guidance offline

`gregale data-api advanced migration explain --baseline <FILE> --current <FILE> [--requests <FILE>] [--dependencies <FILE>] [--coverage-policy <FILE>]`

| Flag | Meaning | |
|---|---|---|
| `--baseline <FILE>` | previous schema contract | required |
| `--current <FILE>` | candidate schema contract | required |
| `--requests <FILE>` | saved API request collection |  |
| `--dependencies <FILE>` | customer-declared consumer dependencies |  |
| `--coverage-policy <FILE>` | explicit verification mappings to review |  |

#### data-api advanced fixture

Build representative migration rehearsal data

`gregale data-api advanced fixture <export>`

##### data-api advanced fixture export

Export allowlisted and explicitly masked related rows

`gregale data-api advanced fixture export --config <FILE> --output <DIR> [--database-url-env <ENV>] [--api-role <ROLE>]`

| Flag | Meaning | |
|---|---|---|
| `--config <FILE>` | JSON column allowlists, masks and root filters | required |
| `--output <DIR>` | new fixture package directory | required |
| `--database-url-env <ENV>` | environment variable holding the local or test PostgreSQL URL (default DATA_API_FIXTURE_DATABASE_URL) |  |
| `--api-role <ROLE>` | source API role used for contract introspection |  |

Examples:

```sh
gregale --json data-api advanced fixture build --config fixture-policy.json --output fixtures/before-upgrade --api-role gregale_data_api
```

#### data-api advanced release

Run local Data API release checks and consolidate reports

`gregale data-api advanced release <verify>`

##### data-api advanced release verify

Run local Data API release checks and consolidate reports

`gregale data-api advanced release verify --config <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--config <FILE>` | version 1 release-check configuration | required |

#### data-api advanced connect

Inspect and connect an existing managed database

`gregale data-api advanced connect [--database <DATABASE>] [--inspect-app <APP>] [--inspect-env <KEY>] [--apply] [--resume] [--verify] [--requalify-plan <FILE>] [--requalify-apply <FILE>] [--plan-sha256 <SHA256>] [--new-receipt <FILE>] [--status] [--receipt <FILE>] [--issuer <HTTPS_URL>] [--jwks-url <HTTPS_URL>] [--audience <AUDIENCE>] [--origins <ORIGINS>] [--output <FILE>] [--numeric-mode <MODE>] [--collection <FILE>] [--prepare-checks <FILE>] [--identities <FILE>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--database <DATABASE>` | existing managed PostgreSQL database |  |
| `--inspect-app <APP>` | use an existing binding and local psql instead |  |
| `--inspect-env <KEY>` | select a binding environment key |  |
| `--apply` | create and verify the read-only API after inspection |  |
| `--resume` | resume verification of a recorded deployment |  |
| `--verify` | rerun recorded read-only authorization checks |  |
| `--requalify-plan <FILE>` | write a reviewed candidate connection plan |  |
| `--requalify-apply <FILE>` | apply a reviewed candidate connection plan |  |
| `--plan-sha256 <SHA256>` | digest of the reviewed requalification plan |  |
| `--new-receipt <FILE>` | new receipt path for requalification |  |
| `--status` | inspect recorded connection progress and resources |  |
| `--receipt <FILE>` | connection receipt path |  |
| `--issuer <HTTPS_URL>` | application JWT issuer |  |
| `--jwks-url <HTTPS_URL>` | application JWKS URL |  |
| `--audience <AUDIENCE>` | application JWT audience |  |
| `--origins <ORIGINS>` | comma-separated browser origins |  |
| `--output <FILE>` | new TypeScript types file |  |
| `--numeric-mode <MODE>` | number, lossless, or exact numeric decoding |  |
| `--collection <FILE>` | read-only two-subject request collection |  |
| `--prepare-checks <FILE>` | generate a new collection from a reviewed visibility matrix |  |
| `--identities <FILE>` | identity-to-JWT-environment mapping |  |

Examples:

```sh
gregale data-api advanced connect notes-data --database notes-db
gregale --json data-api advanced connect notes-data --verify --collection connect.requests.json --identities connect.identities.json
```

Preview public-schema metadata using a provider-managed read-only identity. --apply creates a read-only API, exports types and runs two-subject assertions.

#### data-api advanced transaction

Build a typed atomic business-operation starter

`gregale data-api advanced transaction <init>`

##### data-api advanced transaction init

Generate an editable tenant-scoped order/inventory RPC package

`gregale data-api advanced transaction init --name <NAME> --output <DIR> [--contract <VERSION>]`

| Flag | Meaning | |
|---|---|---|
| `--name <NAME>` | new function/table prefix | required |
| `--output <DIR>` | new transaction package directory | required |
| `--contract <VERSION>` | receipt contract (default v1) | one of `v1` · `v2` |

#### data-api advanced verify

Verify data integrity assertions and project authorization

`gregale data-api advanced verify [release|coverage|init] [--directory <DIR>] [--config <FILE>] [--checks <FILE>] [--access-checks <FILE>] [--fixture <FILE>]`

| Flag | Meaning | |
|---|---|---|
| `--directory <DIR>` | Data API project directory (default .) |  |
| `--config <FILE>` | project-relative development config |  |
| `--checks <FILE>` | version 1 named SQL assertion manifest (or use --access-checks) |  |
| `--access-checks <FILE>` | request collection or version 3/4/5 guided RLS check manifest |  |
| `--fixture <FILE>` | SQL fixture for the current schema (default: configured seed) |  |

Examples:

```sh
gregale --json data-api advanced verify --checks data-checks.json --fixture fixture.sql
```

Runs locally.

##### data-api advanced verify release

Run local Data API release checks and consolidate reports

`gregale data-api advanced verify release --config <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--config <FILE>` | version 1 release-check configuration | required |

##### data-api advanced verify coverage

Check customer-declared verification coverage offline

`gregale data-api advanced verify coverage --schema <FILE> --policy <FILE> [--verification <FILE>] [--plans <FILE>] [--baseline-schema <FILE>] [--check]`

| Flag | Meaning | |
|---|---|---|
| `--schema <FILE>` | current saved schema contract | required |
| `--policy <FILE>` | explicit relation requirements and named check mappings | required |
| `--verification <FILE>` | data-api verify JSON report |  |
| `--plans <FILE>` | budget-checked data-api explain JSON report |  |
| `--baseline-schema <FILE>` | previous contract to identify newly added relations |  |
| `--check` | fail if customer-required coverage is missing |  |

##### data-api advanced verify init

Generate editable verification templates offline

`gregale data-api advanced verify init --schema <FILE> --config <FILE> --output <DIR> [--plans <FILE>]`

| Flag | Meaning | |
|---|---|---|
| `--schema <FILE>` | saved schema contract | required |
| `--config <FILE>` | development config containing identity names | required |
| `--output <DIR>` | new verification package directory | required |
| `--plans <FILE>` | successful explain JSON report for query budgets |  |

#### data-api advanced explain

Review saved read-query plans against a disposable local database

`gregale data-api advanced explain [--directory <DIR>] [--config <FILE>] --collection <FILE> [--fixture <FILE>] [--scenario <NAME>] [--baseline <FILE>] [--check] [--budget <FILE>]`

| Flag | Meaning | |
|---|---|---|
| `--directory <DIR>` | Data API project directory (default .) |  |
| `--config <FILE>` | project-relative development config |  |
| `--collection <FILE>` | saved API request collection | required |
| `--fixture <FILE>` | representative SQL fixture (default: configured seed) |  |
| `--scenario <NAME>` | one named collection scenario |  |
| `--baseline <FILE>` | previous explain JSON report for estimated plan comparison |  |
| `--check` | fail when query budgets or coverage checks fail |  |
| `--budget <FILE>` | version 1 query budget JSON (requires --check and --baseline) |  |

Examples:

```sh
gregale --json data-api advanced explain --collection data-api.requests.json --fixture fixtures/before-upgrade/fixture.sql
```

#### data-api advanced install

Install or restore a verified Data API SDK bundle

`gregale data-api advanced install [--bundle <MANIFEST>] [--directory <DIR>] [--client-directory <DIR>] [--workspace-root <DIR>] [--base-url <HTTPS_URL>] [--restore] [--from <DIR>]`

| Flag | Meaning | |
|---|---|---|
| `--bundle <MANIFEST>` | approved local data-api-bundle.json |  |
| `--directory <DIR>` | project directory (default .) |  |
| `--client-directory <DIR>` | client directory relative to the project (default .) |  |
| `--workspace-root <DIR>` | npm workspace root relative to the project |  |
| `--base-url <HTTPS_URL>` | immutable artifact directory for future restoration |  |
| `--restore` | restore the committed artifact pin |  |
| `--from <DIR>` | local artifact directory for restoration |  |

Examples:

```sh
gregale data-api advanced install --bundle /path/to/data-api-bundle.json
gregale data-api advanced install --restore
```

#### data-api advanced check

Check compatibility and committed types without rewriting files

`gregale data-api advanced check --baseline <FILE> --types <FILE> [--current <FILE>] [--approval <FILE>] [--timeout <DURATION>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--baseline <FILE>` | committed JSON contract baseline | required |
| `--types <FILE>` | committed TypeScript types to compare | required |
| `--current <FILE>` | saved current contract for an offline check; omit the app name |  |
| `--approval <FILE>` | reviewed breaking changes bound to both fingerprints |  |
| `--timeout <DURATION>` | entire check deadline (default 2m, maximum 1h) |  |

Examples:

```sh
gregale --json data-api advanced check notes-data --baseline schema.json --types client/src/database.types.ts
gregale data-api advanced check --current candidate.json --baseline schema.json --types client/src/database.types.ts
```

#### data-api advanced diff

Compare the current schema with a saved JSON baseline

`gregale data-api advanced diff --baseline <FILE> [--current <FILE>] [--check] [--check-compatible] [--approval <FILE>] [--accept-contract <FILE>] [--dependencies <FILE>] [--timeout <DURATION>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--baseline <FILE>` | JSON snapshot exported with types --snapshot | required |
| `--current <FILE>` | compare a saved current contract offline; omit the app name |  |
| `--check` | fail on unapproved breaking contract changes |  |
| `--check-compatible` | fail on unapproved breaking changes (alias of --check) |  |
| `--approval <FILE>` | reviewed changes bound to both contract fingerprints |  |
| `--accept-contract <FILE>` | write an owner runtime policy; requires zero breaking changes |  |
| `--dependencies <FILE>` | customer-declared saved-view and RPC dependencies for impact reporting |  |
| `--timeout <DURATION>` | task wait deadline (default 2m) |  |

Examples:

```sh
gregale data-api advanced diff notes-data --baseline schema.json --check
```

#### data-api advanced refresh

Request a fresh restart to reload the database schema

`gregale data-api advanced refresh [--wait] [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | wait for fresh-restart completion and Data API readiness |  |
| `--timeout <DURATION>` | complete wait deadline (default 5m, maximum 1h; requires --wait) |  |

Examples:

```sh
gregale data-api advanced refresh notes-data --wait --timeout 5m
```

#### data-api advanced replay

Verify saved authorization scenarios against the hosted API

`gregale data-api advanced replay --collection <FILE> --identities <FILE> [--scenario <NAME>] [--refresh-token-env <ENV>] [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--collection <FILE>` | saved request collection | required |
| `--identities <FILE>` | JSON map of identities to JWT environment variables | required |
| `--scenario <NAME>` | select one named scenario |  |
| `--refresh-token-env <ENV>` | optional private refresh token environment variable |  |
| `--timeout <DURATION>` | replay deadline (default 5m, maximum 1h) |  |

Examples:

```sh
gregale data-api advanced replay notes-data --collection data-api.requests.json --identities data-api.identities.json --scenario notes-rls
```

### data-api serve

Run a disposable local Data API with test identities

`gregale data-api serve [--config <FILE>] [--directory <DIR>] [--output <FILE>] [--port <PORT>] [--check] [--check-types] [--browser] [--behavior-baseline <FILE>] [--behavior-output <FILE>] [--behavior-replays <FILE>] [--validators] [--numeric-mode <MODE>] [--once] [--follow] [--baseline <FILE>] [--check-breaking] [--approval <FILE>] [--accepted-contracts <FILE>] [--replay <FILE>] [--scenario <NAME>]`

| Flag | Meaning | |
|---|---|---|
| `--config <FILE>` | project-relative development config (default: data-api.dev.json) |  |
| `--directory <DIR>` | project directory (default .) |  |
| `--output <FILE>` | types output relative to the project |  |
| `--port <PORT>` | loopback gateway port (default 8080; 0 selects a free port) |  |
| `--check` | run configured client checks |  |
| `--check-types` | compare committed types without rewriting them (requires --once) |  |
| `--browser` | serve the starter browser with local test identities |  |
| `--behavior-baseline <FILE>` | owner-only policy and RPC behavior baseline (requires --once) |  |
| `--behavior-output <FILE>` | save behavior digests after authorization checks (requires --once) |  |
| `--behavior-replays <FILE>` | required authorization scenarios for changed behavior objects |  |
| `--validators` | generate runtime table and RPC argument validators alongside types |  |
| `--numeric-mode <MODE>` | TypeScript numbers: number, lossless decimal strings, or exact tagged numbers | one of `number` · `lossless` · `exact` |
| `--once` | verify and exit, removing disposable containers |  |
| `--follow` | watch migrations and refresh API/types (default true; use --watch=false to disable) (also --watch) |  |
| `--baseline <FILE>` | read-only saved contract (default: last successful local contract) |  |
| `--check-breaking` | reject breaking changes; requires an existing baseline |  |
| `--approval <FILE>` | reviewed compatibility approvals; requires --baseline and --check-breaking |  |
| `--accepted-contracts <FILE>` | project-relative reviewed runtime contract policy |  |
| `--replay <FILE>` | replay saved requests relative to the project (requires --once) |  |
| `--scenario <NAME>` | select one named scenario (requires --replay) |  |

Examples:

```sh
gregale data-api serve --check
gregale data-api serve --port 0 --check --once
```

### data-api agents

Per-agent MCP data scopes: tables, functions, subject, read-only

#### data-api agents mode

Let unlisted agents in (all) or refuse them (only-listed)

`gregale data-api agents mode <set> <name> <all|only-listed>`

Examples:

```sh
gregale data-api agents mode set shop-data only-listed
```

Your own keys and sessions are never agents and keep working.

##### data-api agents mode set

Let unlisted agents in (all) or refuse them (only-listed)

`gregale data-api agents mode set <name> <all|only-listed>`

Examples:

```sh
gregale data-api agents mode set shop-data only-listed
```

Your own keys and sessions are never agents and keep working.

#### data-api agents create

Give an agent connection its own scope, or change it

`gregale data-api agents create --connection <ID> [--tables <TABLE[,...]>] [--functions <FUNCTION[,...]>] [--subject <SUBJECT>] [--read-only] <name> <agent>`

| Flag | Meaning | |
|---|---|---|
| `--connection <ID>` | the agent&#39;s connection id | required |
| `--tables <TABLE[,...]>` | tables and views the agent may use (bare: the default schema; schema.name otherwise) |  |
| `--functions <FUNCTION[,...]>` | functions the agent may call (bare: the default schema; schema.name otherwise) |  |
| `--subject <SUBJECT>` | JWT subject the agent acts as under RLS (default: the API&#39;s --mcp-subject) |  |
| `--read-only` | the agent may only read |  |

Examples:

```sh
gregale data-api agents create shop-data support-bot --connection 55555555-5555-5555-5555-555555555555 --tables orders,customers --functions refund_order --subject svc_support --read-only
```

--connection is the id `gregale mcp connection list` shows; it covers agent keys and hosted OAuth connections alike.

With neither list the agent reaches every table and function; once either is given both are allowlists, so --tables alone allows no function calls.

Requests carry the gregale_agent claim for row-level security once the API runs a runtime deployed after this release.

#### data-api agents list

List agent scopes and whether unlisted agents may connect

`gregale data-api agents list <name>`

Examples:

```sh
gregale data-api agents list shop-data
```

#### data-api agents delete

Remove an agent&#39;s scope

`gregale data-api agents delete <name> <agent>`

Examples:

```sh
gregale data-api agents delete shop-data support-bot
```

#### data-api agents activity

Recent agent writes, deletes, file links and refusals

`gregale data-api agents activity [--agent <AGENT>] [--limit <N>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--agent <AGENT>` | only this agent&#39;s activity |  |
| `--limit <N>` | events to show, 1 to 100 (default 20) |  |

Examples:

```sh
gregale data-api agents activity shop-data --agent support-bot
```

Reads are not recorded.

### data-api storage

File storage governed by RLS on storage_objects

#### data-api storage export

Print the storage_objects migration

`gregale data-api storage export [--schema <SCHEMA>] [--upgrade] [--sessions] [--maintenance]`

| Flag | Meaning | |
|---|---|---|
| `--schema <SCHEMA>` | the Data API&#39;s first exposed schema (default api) |  |
| `--upgrade` | print the upgrade for a storage_objects table without object_key |  |
| `--sessions` | include durable uploads, receipts and conditional replacement |  |
| `--maintenance` | include owner-only cleanup leases and reference guards |  |

Examples:

```sh
gregale data-api storage export > migrations/0005_storage.sql
gregale data-api storage export --upgrade > migrations/0009_storage_object_keys.sql
```

Includes the table, RLS, guard trigger and example policies.

--upgrade prints the object_key column for a table created before it.

#### data-api storage enable

Bind a bucket read-write and turn storage on

`gregale data-api storage enable --bucket <BUCKET> [--env <SCOPE>] [--region <REGION>] [--max-object-bytes <N>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--bucket <BUCKET>` | bucket to store files in (created and bound when needed) | required |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--region <REGION>` | object-storage region for a new bucket |  |
| `--max-object-bytes <N>` | largest upload in bytes (default 25 MiB, at most 100 MiB) |  |
| `--no-restart` | store settings without a fresh restart |  |

Examples:

```sh
gregale data-api storage enable shop-data --bucket uploads
```

#### data-api storage status

Show whether storage is on and its bound buckets

`gregale data-api storage status [--env <SCOPE>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope (also --scope) |  |

#### data-api storage link

Make a signed link to a stored file, up to 7 days

`gregale data-api storage link [--expires <DURATION>] [--download] [--download-as <NAME>] <name> <bucket/file>`

| Flag | Meaning | |
|---|---|---|
| `--expires <DURATION>` | how long the link works, 1s to 7d (default 1h) |  |
| `--download` | save the file instead of showing it |  |
| `--download-as <NAME>` | save the file under this name |  |

Examples:

```sh
gregale data-api storage link shop-data uploads/alice/invoice.pdf --expires 7d --download
```

Anyone with the link can download the file until it expires; replacing or removing the file ends it early.

Signs through the API&#39;s MCP data tools, so storage_objects&#39; policies decide as their subject (configure --mcp on).

#### data-api storage disable

Turn storage off; buckets stay bound and keep their files

`gregale data-api storage disable [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | store settings without a fresh restart |  |

### data-api hooks

Change hooks: publish committed row changes as events

#### data-api hooks export

Print the change hooks migration

`gregale data-api hooks export [--schema <SCHEMA>] [--upgrade]`

| Flag | Meaning | |
|---|---|---|
| `--schema <SCHEMA>` | the Data API&#39;s first exposed schema (default api) |  |
| `--upgrade` | print the backlog bound and observation upgrade for an existing installation |  |

Examples:

```sh
gregale data-api hooks export > migrations/0006_change_hooks.sql
gregale data-api hooks export --upgrade > migrations/0009_change_hooks_bound.sql
```

Creates the change event table, its trigger and the enable and disable helpers.

Changes stop recording while 100,000 wait to publish. --upgrade prints only that bound for hooks installed before it.

#### data-api hooks enable

Publish recorded changes as events from the Data API app&#39;s source

`gregale data-api hooks enable [--drain-every <DURATION|off>] [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--drain-every <DURATION|off>` | wake a parked API this often to publish waiting changes (1m-30m dividing an hour, 1h-12h dividing a day, or 24h) |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | store settings without a fresh restart |  |

Examples:

```sh
gregale data-api hooks enable shop-data
gregale data-api hooks enable shop-data --drain-every 5m
```

--drain-every adds a platform cron that wakes a parked API so changes other writers recorded publish; it counts against the plan&#39;s cron limits and each run is app time.

Only production publishes, and only on a platform that accepts runtime reports; otherwise enable changes nothing.

#### data-api hooks status

Show change hooks, their drain schedule and delivery

`gregale data-api hooks status [--env <SCOPE>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope (also --scope) |  |

#### data-api hooks disable

Stop publishing and remove the drain schedule

`gregale data-api hooks disable [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | store settings without a fresh restart |  |

#### data-api hooks subscribe

Deliver a table&#39;s row changes to a webhook, without code

`gregale data-api hooks subscribe [--webhook <URL>] [--changed <COL[,...]>] [--where <COL=VALUE>] [--secret <SECRET>] <name> <schema.table> [insert|update|delete...]`

| Flag | Meaning | |
|---|---|---|
| `--webhook <URL>` | the URL to deliver changes to (required) |  |
| `--changed <COL[,...]>` | deliver updates only when one of these columns changed |  |
| `--where <COL=VALUE>` | deliver only rows holding this value (repeatable; the old row for deletes) |  |
| `--secret <SECRET>` | signing secret for a new webhook (generated when empty) |  |

Examples:

```sh
gregale data-api hooks subscribe shop-data api.orders update --changed status --where status=paid --webhook https://example.com/orders
gregale data-api hooks subscribe shop-data api.users insert --webhook https://hooks.zapier.com/hooks/catch/1/abc/
```

An existing webhook of the app for the URL gains the rule (a rule for the same table is replaced); otherwise a webhook for row changes only is created and its signing secret shown once.

Deliveries are data_api.change events signed, retried and logged like every app webhook. The table must be hooked and change hooks enabled.

#### data-api hooks unsubscribe

Stop delivering a table&#39;s row changes to webhooks

`gregale data-api hooks unsubscribe [--webhook <URL>] <name> <schema.table>`

| Flag | Meaning | |
|---|---|---|
| `--webhook <URL>` | only this webhook (default: every webhook with a rule for the table) |  |

Examples:

```sh
gregale data-api hooks unsubscribe shop-data api.orders
```

A webhook left without rules stops receiving row changes; one that received nothing else is deleted.

#### data-api hooks actions

List the webhooks that receive row changes and their rules

`gregale data-api hooks actions <name>`

#### data-api hooks test

Send a sample change to a webhook to check the receiver

`gregale data-api hooks test [--webhook <URL>] [--table <SCHEMA.TABLE>] [--op <insert|update|delete>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--webhook <URL>` | the webhook&#39;s URL (required) |  |
| `--table <SCHEMA.TABLE>` | the rule to sample (default the first) |  |
| `--op <insert|update|delete>` | the operation to sample (default the rule&#39;s first) |  |

Examples:

```sh
gregale data-api hooks test shop-data --webhook https://example.com/orders
```

The delivery is signed and retried like a real one and carries &#34;test&#34;: true; it matches one of the webhook&#39;s rules.

### data-api integrate

Add typed Data API access to a TypeScript app

`gregale data-api integrate [--hosted <NAME>] [--receipt <FILE>] [--relation <NAME>] [--order-by <COLUMN>] [--assertion <FILE>] [--token-env <ENV>] [--directory <DIR>] [--client-directory <DIR>] [--bundle <MANIFEST>] [--sdk-version <VERSION>] [--numeric-mode <MODE>] [--resume] [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--hosted <NAME>` | use a verified hosted connection instead of local development |  |
| `--receipt <FILE>` | hosted connection receipt |  |
| `--relation <NAME>` | hosted public relation to read |  |
| `--order-by <COLUMN>` | optional hosted relation ordering column |  |
| `--assertion <FILE>` | JSON array of expected hosted rows |  |
| `--token-env <ENV>` | application JWT environment variable for hosted verification |  |
| `--directory <DIR>` | existing project directory (default .) |  |
| `--client-directory <DIR>` | npm client directory relative to the project (default .) |  |
| `--bundle <MANIFEST>` | approved local data-api-bundle.json, instead of npm (offline or regulated installs) |  |
| `--sdk-version <VERSION>` | exact public @gregale/data version (default: the version this CLI was built with) |  |
| `--numeric-mode <MODE>` | number or exact locally; hosted mode uses the connection mode |  |
| `--resume` | continue an existing integration without rewriting setup |  |
| `--dry-run` | preview files and installation without writing or starting services |  |

Examples:

```sh
gregale data-api integrate --dry-run
gregale data-api integrate
gregale data-api integrate --bundle /path/to/data-api-bundle.json
```

Default mode sets up local development and two-user authorization checks. Hosted mode uses a verified connection and a customer-supplied read assertion.

### data-api onboard

Create and verify a local typed application with two-user isolation

`gregale data-api onboard [--template <NAME>] --path <DIR> [--bundle <MANIFEST>] [--sdk-version <VERSION>] [--start]`

| Flag | Meaning | |
|---|---|---|
| `--template <NAME>` | data-api-starter or data-api-teams | one of `data-api-starter` · `data-api-teams` |
| `--path <DIR>` | new starter project directory | required |
| `--bundle <MANIFEST>` | approved local data-api-bundle.json, instead of npm (offline or regulated installs) |  |
| `--sdk-version <VERSION>` | exact public @gregale/data version (default: the version this CLI was built with) |  |
| `--start` | start the verified API and browser example |  |

Examples:

```sh
gregale data-api onboard --path notes
gregale data-api onboard --path notes --bundle /path/to/data-api-bundle.json
```

### data-api create

Deploy a managed PostgREST Data API

`gregale data-api create --database <DATABASE> [--schema <SCHEMA>] [--read-only] [--env <SCOPE>] [--issuer <HTTPS_URL>] [--jwks-url <HTTPS_URL>] [--audience <AUDIENCE>] [--origins <ORIGINS>] [--resume] [--public-read <SCHEMA.RELATION[,...]>] [--public-rpc <SCHEMA.FUNCTION[,...]>] [--aggregates] [--migrations <DIR>] [--separate-migrations] [--release-command <COMMAND>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--database <DATABASE>` | ready managed database name or ID | required |
| `--schema <SCHEMA>` | exposed schema (api, or public with --read-only) |  |
| `--read-only` | use a SELECT-only public-schema binding and reject mutations |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--issuer <HTTPS_URL>` | application JWT issuer |  |
| `--jwks-url <HTTPS_URL>` | application JWKS URL |  |
| `--audience <AUDIENCE>` | application JWT audience |  |
| `--origins <ORIGINS>` | comma-separated browser origins |  |
| `--resume` | resume configuration and deployment of an existing app |  |
| `--public-read <SCHEMA.RELATION[,...]>` | relations readable without a token (RLS tables or security-invoker views) |  |
| `--public-rpc <SCHEMA.FUNCTION[,...]>` | approved STABLE or IMMUTABLE functions callable without a token by GET |  |
| `--aggregates` | enable aggregate queries; requires installed SQL deadline functions |  |
| `--migrations <DIR>` | migration directory run as the app&#39;s release task (default ./migrations when present) |  |
| `--separate-migrations` | apply migrations from a separate app (needed for coordinated refresh) |  |
| `--release-command <COMMAND>` | release command (default node migrations/release.mjs) |  |

Examples:

```sh
gregale data-api create shop-data --database shop-db --issuer https://id.example.com/ --jwks-url https://id.example.com/jwks.json --audience shop
```

One app serves the API and runs migrations as its release task; --separate-migrations and --read-only keep the schema owned elsewhere.

### data-api policy

Write starter row-level security policies as a migration

#### data-api policy add

Write the next numbered migration enabling RLS on a table

`gregale data-api policy add [--owner-column <COLUMN>] [--tenant-column <COLUMN>] [--tenant-claim <CLAIM>] [--write-roles <ROLES>] [--public-read] [--migrations <DIR>] [--print] <schema.table>`

| Flag | Meaning | |
|---|---|---|
| `--owner-column <COLUMN>` | column holding the owning user&#39;s JWT sub |  |
| `--tenant-column <COLUMN>` | column holding the tenant |  |
| `--tenant-claim <CLAIM>` | JWT claim compared with --tenant-column (default org_id, a Gregale Auth app&#39;s organization) |  |
| `--write-roles <ROLES>` | org_role values that may insert, update and delete (e.g. owner,admin); other members only read |  |
| `--public-read` | allow reading every row (pair with data-api configure --public-read) |  |
| `--migrations <DIR>` | migration directory (default migrations) |  |
| `--print` | print the migration instead of writing it |  |

Examples:

```sh
gregale data-api policy add api.notes --owner-column subject
gregale data-api policy add api.orders --tenant-column org_id --write-roles owner,admin
gregale data-api policy add api.countries --public-read --print
```

Writes migrations/sql/NNNN_rls_&lt;table&gt;.sql; nothing is applied until you deploy.

--owner-column and --tenant-column combine; --public-read is a separate read-only policy.

Tokens carry org_id and org_role once the Auth app turns on org claims.

### data-api search

Add vector similarity search to a table as a migration

#### data-api search add

Write a migration adding a pgvector column, index and match RPC

`gregale data-api search add [--dimensions <N>] [--embed-with <MODEL>] [--text <COLUMNS>] [--language <CONFIG>] [--text-column <NAME>] [--hybrid] [--drain-every <DURATION>] [--app <NAME>] [--source <COLUMNS>] [--embedding <COLUMN>] [--distance <cosine|l2|inner>] [--function <NAME>] [--migrations <DIR>] [--print] <schema.table>`

| Flag | Meaning | |
|---|---|---|
| `--dimensions <N>` | embedding length of your model, at most 2000 (known for text-embedding-3-small) |  |
| `--embed-with <MODEL>` | embedding model the Data API calls through the AI gateway |  |
| `--text <COLUMNS>` | full-text search over these columns, most important first (search_&lt;table&gt;) |  |
| `--language <CONFIG>` | text search configuration for --text (default english; simple, german, ...) |  |
| `--text-column <NAME>` | generated tsvector column for --text (default search_text) |  |
| `--hybrid` | with --text and --embed-with, also write hybrid_search_&lt;table&gt; merging keyword and vector rankings |  |
| `--drain-every <DURATION>` | also wake the parked Data API (--app) this often to embed queued rows |  |
| `--app <NAME>` | the Data API app, for --drain-every |  |
| `--source <COLUMNS>` | comma-separated text columns to embed (with --embed-with) |  |
| `--embedding <COLUMN>` | vector column, added when missing (default embedding) |  |
| `--distance <cosine|l2|inner>` | distance the index and RPC use (default cosine) | one of `cosine` · `l2` · `inner` |
| `--function <NAME>` | RPC name (default match_&lt;table&gt;) |  |
| `--migrations <DIR>` | migration directory (default migrations) |  |
| `--print` | print the migration instead of writing it |  |

Examples:

```sh
gregale data-api search add api.docs --text title,body
gregale data-api search add api.docs --embed-with text-embedding-3-small --source title,body --text title,body --hybrid
gregale data-api search add api.docs --embed-with text-embedding-3-small --source title,body
gregale data-api search add api.docs --dimensions 1536
gregale data-api search add api.products --dimensions 768 --embedding image_vector --distance l2 --print
```

Writes migrations/sql/NNNN_search_&lt;table&gt;.sql with an HNSW index and match_&lt;table&gt;(query_embedding, match_count).

The RPC runs as the caller, so row-level security filters matches. Enable pgvector first: gregale postgres extensions enable DATABASE vector on native PostgreSQL, otherwise CREATE EXTENSION IF NOT EXISTS vector in an earlier migration.

With --embed-with the Data API embeds --source columns through the app&#39;s AI integration (gregale add ai --app NAME), existing rows in the background, and the RPC also takes query text.

#### data-api search drain

Wake a parked Data API on a schedule to embed queued rows

`gregale data-api search drain [--every <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--every <DURATION>` | 1m-30m dividing an hour, 1h-12h dividing a day, 24h, or off |  |

Examples:

```sh
gregale data-api search drain shop-data --every 10m
gregale data-api search drain shop-data --every off
```

Shares the change hooks drain cron: one platform cron per app. Each wake is billed run time and counts against the plan&#39;s cron limit (none on Free).

#### data-api search test

Show keyword, vector and hybrid results for a query side by side

`gregale data-api search test [--limit <N>] [--show <COL[,...]>] <name> <schema.table> <query>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | results per ranking, 1 to 20 (default 5) |  |
| `--show <COL[,...]>` | columns to print per result (default id and the first text column) |  |

Examples:

```sh
gregale data-api search test shop-data api.docs "refund policy"
gregale data-api search test shop-data api.docs "how long do refunds take" --show id,title --limit 10
```

Calls search_&lt;table&gt;, match_&lt;table&gt; and hybrid_search_&lt;table&gt; through the MCP data tools, as their subject, so turn them on first (data-api configure NAME --mcp on --mcp-read-only).

Vector and hybrid queries are embedded like any search, so they count as AI usage.

#### data-api search costs

Show embedding calls, tokens and cost per table

`gregale data-api search costs [--days <N>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--days <N>` | UTC days to sum, ending today, 1 to 31 (default 7) |  |

Examples:

```sh
gregale data-api search costs shop-data
gregale data-api search costs shop-data --days 30
```

Reads the app&#39;s AI integrations&#39; usage by the data_api_table tag the runtime adds to every embedding call, indexing and search queries alike.

#### data-api search status

Show embedding progress the Data API last reported, without waking it

`gregale data-api search status <name>`

Examples:

```sh
gregale data-api search status shop-data
```

Per embedded table: rows waiting, rows failed and the last failure code. Reported with usage reporting, at most once a minute.

### data-api insights

Rank query shapes by database time and advise missing indexes

`gregale data-api insights [--since <DURATION|RFC3339>] [--sort <time|p95|requests>] [--limit <N>] [--min-ms <MS>] [--compare-deploy] [--write-migration <SHAPE>] [--migrations <DIR>] [--alert-over <DURATION>] [--alert-channel <ID[,...]>] [--alert-count <N>] [--alert-window <WINDOW>] [--alert-off] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION|RFC3339>` | lookback (default 24h) |  |
| `--sort <time|p95|requests>` | rank by total database time (default), p95 or requests | one of `time` · `p95` · `requests` |
| `--limit <N>` | shapes to show, 1 to 100 (default 10) |  |
| `--min-ms <MS>` | p95 below which a shape gets no index advice (default 20) |  |
| `--compare-deploy` | compare each shape with the deployment before the live one |  |
| `--write-migration <SHAPE>` | write the advised index for the shape with this id prefix |  |
| `--migrations <DIR>` | migration directory whose sql/ receives the file (default migrations) |  |
| `--alert-over <DURATION>` | alert on requests at least this slow, such as 500ms |  |
| `--alert-channel <ID[,...]>` | notification channels the alert notifies (id or name) |  |
| `--alert-count <N>` | slow requests in the window that fire the alert (default 5) |  |
| `--alert-window <WINDOW>` | 5m, 15m, 1h, 6h or 24h (default 15m) | one of `5m` · `15m` · `1h` · `6h` · `24h` |
| `--alert-off` | remove the slow-query alert |  |
| `--no-restart` | store the slow-query setting without a fresh restart |  |

Examples:

```sh
gregale data-api insights shop-data
gregale data-api insights shop-data --compare-deploy
gregale data-api insights shop-data --write-migration 3f2a9c1b04de
gregale data-api insights shop-data --alert-over 500ms --alert-channel ops
```

Reads the request log&#39;s query shapes (columns and operators, never values; on for new Data APIs, `configure --query-shapes on` for older ones) and the live indexes through the API&#39;s MCP data tools.

--write-migration writes CREATE INDEX IF NOT EXISTS to migrations/sql; building it blocks writes to the table (not reads) until it finishes.

--alert-over logs requests at or over the threshold and alerts when --alert-count of them land in --alert-window.

### data-api history

Row history: who changed which columns of a row, and when

#### data-api history add

Write a migration recording every change to a table

`gregale data-api history add [--exclude <COLUMNS>] [--keep <DURATION>] [--migrations <DIR>] [--print] <schema.table>`

| Flag | Meaning | |
|---|---|---|
| `--exclude <COLUMNS>` | comma-separated columns never recorded, such as password_hash |  |
| `--keep <DURATION>` | delete entries older than this, 1d to 3650d (default: keep forever) |  |
| `--migrations <DIR>` | migration directory whose sql/ receives the file (default ./migrations) |  |
| `--print` | print the migration instead of writing it |  |

Examples:

```sh
gregale data-api history add api.orders
gregale data-api history add api.users --exclude password_hash --keep 365d
```

Writes migrations/sql/NNNN_history_&lt;table&gt;.sql: a trigger records inserts, updates (changed columns only) and deletes with who made them (user sub, server key, job, or SQL session) and the request id.

Read a row&#39;s history with &lt;schema&gt;.history_&lt;table&gt;(row_key =&gt; &#39;{&#34;id&#34;: 1}&#39;): callers see the history of rows they can read now; a deleted row&#39;s history only server keys and jobs see.

Vectors and tsvectors are never recorded. The table needs a primary key.

#### data-api history show

Print a row&#39;s history as a timeline of changes

`gregale data-api history show [--limit <N>] <name> <schema.table> <col=value>...`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | entries to show, newest first, 1 to 200 (default 20) |  |

Examples:

```sh
gregale data-api history show shop-data api.orders id=42
```

Reads through the MCP data tools as their subject, so turn them on first (data-api configure NAME --mcp on --mcp-read-only).

#### data-api history restore

Undo a change, a request or a job run from row history

`gregale data-api history restore [--request <ID>] [--job <JOB>] [--as-of] [--force] [--schema <SCHEMA>] [--yes] <name> [entry]`

| Flag | Meaning | |
|---|---|---|
| `--request <ID>` | undo every change this request id made |  |
| `--job <JOB>` | undo every change of this scheduled job&#39;s latest run |  |
| `--as-of` | put the whole row back as it was right after the entry |  |
| `--force` | restore even when a later change touched the same columns |  |
| `--schema <SCHEMA>` | schema holding history_restore (default api) |  |
| `--yes` | apply the restore; without it, only show what it would change |  |

Examples:

```sh
gregale data-api history restore shop-data 42
gregale data-api history restore shop-data 42 --as-of --yes
gregale data-api history restore shop-data --job cleanup --yes
```

ENTRY is a #number from history show: an update gets its old values back, a delete re-inserts the row, an insert deletes it. --as-of puts the whole row back as it was right after the entry.

--request ID or --job JOB undoes every change of one request, or of the job&#39;s latest run, newest first, in one transaction.

Without --yes it is a dry run that shows the change. A later change to the same columns refuses the restore unless --force.

Runs through the MCP data tools as their subject with writes on (data-api configure NAME --mcp on): row-level security decides what it may write. Excluded columns stay empty on a re-inserted row.

### data-api cron

Scheduled jobs: call an exposed function on a schedule

#### data-api cron add

Schedule a job, or change one

`gregale data-api cron add --call <SCHEMA.FUNCTION> --schedule <CRON> [--args <JSON>] [--as <SUBJECT>] [--timezone <TZ>] [--alert <CHANNEL[,...]|off>] [--alert-after <N>] <name> <job>`

| Flag | Meaning | |
|---|---|---|
| `--call <SCHEMA.FUNCTION>` | the exposed function to call | required |
| `--schedule <CRON>` | 5-field cron schedule, e.g. &#34;0 3 * * *&#34; | required |
| `--args <JSON>` | JSON object of arguments, at most 4 KiB |  |
| `--as <SUBJECT>` | JWT subject the job acts as under RLS (default: none) |  |
| `--timezone <TZ>` | IANA timezone for the schedule (default UTC) |  |
| `--alert <CHANNEL[,...]|off>` | notification channels (id or name) to alert when runs fail; off removes the alert |  |
| `--alert-after <N>` | failed runs within 24h that fire the alert (default 1) |  |

Examples:

```sh
gregale data-api cron add shop-data cleanup --call api.delete_expired_sessions --schedule "0 3 * * *"
gregale data-api cron add shop-data digest --call api.send_digest --schedule "0 8 * * 1" --timezone Europe/Istanbul --args '{"days":7}' --alert ops-email
```

A job calls one function the API exposes, with fixed arguments, as the cron identity: claims gregale_access=cron and gregale_cron_job=&lt;job&gt;, plus sub with --as. RLS applies; it never runs as the owner.

Each job is one cron on the Data API app and counts toward the plan&#39;s cron limit. Runs get the cron&#39;s history, retries and alerts.

Stores the definition as a sealed app secret and restarts the API so it reads it (a parked API reads it on its next wake).

#### data-api cron list

List scheduled jobs with their schedule, function and last run

`gregale data-api cron list <name>`

Examples:

```sh
gregale data-api cron list shop-data
```

#### data-api cron run

Run a job now and wait for its outcome

`gregale data-api cron run [--wait <DURATION>] <name> <job>`

| Flag | Meaning | |
|---|---|---|
| `--wait <DURATION>` | how long to wait for the run, up to 10m (default 1m; 0 returns once queued) |  |

Examples:

```sh
gregale data-api cron run shop-data cleanup
```

#### data-api cron runs

Show a job&#39;s recent runs: outcome, duration and error

`gregale data-api cron runs [--limit <N>] <name> <job>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | runs to show, 1 to 100 (default 20) |  |

Examples:

```sh
gregale data-api cron runs shop-data cleanup
```

#### data-api cron remove

Remove a job: its cron, alert and definition

`gregale data-api cron remove <name> <job>`

Examples:

```sh
gregale data-api cron remove shop-data cleanup
```

### data-api deploy

Deploy the current Data API runtime and run migrations on release

`gregale data-api deploy [--migrations <DIR>] [--runtime-only] [--release-command <COMMAND>] [--env <SCOPE>] [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--migrations <DIR>` | migration directory run with MIGRATION_DATABASE_URL (default ./migrations on a single-app API) |  |
| `--runtime-only` | deploy only the runtime, even when ./migrations exists |  |
| `--release-command <COMMAND>` | release command (default node migrations/release.mjs) |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--timeout <DURATION>` | deployment and release wait (default 15m) |  |

Examples:

```sh
gregale data-api deploy shop-data --migrations migrations
gregale data-api deploy shop-data
```

Deploys the runtime the control plane serves.

A single-app API deployed from a directory holding migrations/ runs them without --migrations; --runtime-only upgrades the runtime alone.

### data-api delete

Revoke a Data API&#39;s database bindings and delete the app

`gregale data-api delete [--yes] [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm deletion without prompting |  |
| `--timeout <DURATION>` | maximum time for the API calls (default 2m) |  |

Examples:

```sh
gregale data-api delete shop-data --yes
```

Deleting the app alone is refused while its bindings are live.

An API with storage buckets is refused before anything is revoked: delete its buckets first.

### data-api configure

Change access, aggregates, usage reporting or caps

`gregale data-api configure [--public-read <SCHEMA.RELATION[,...]>] [--no-public-read] [--public-rpc <SCHEMA.FUNCTION[,...]>] [--no-public-rpc] [--allow-without-rls <SCHEMA.RELATION[,...]>] [--no-allow-without-rls] [--public-read-cache <DURATION|off>] [--usage-reporting <on|off>] [--shared-budget <POLICY>] [--monthly-caps <requests=N[,anonymous=N]|off>] [--aggregates <on|off>] [--query-shapes <on|off>] [--engine-batching <on|off>] [--pool <N|default>] [--server-key-concurrency <N|default>] [--server-key-rate-limit <N[,burst=M]|off>] [--mcp <on|off>] [--mcp-subject <SUBJECT>] [--mcp-read-only] [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--public-read <SCHEMA.RELATION[,...]>` | relations readable without a token |  |
| `--no-public-read` | disable anonymous reads |  |
| `--public-rpc <SCHEMA.FUNCTION[,...]>` | approved STABLE or IMMUTABLE functions callable without a token by GET |  |
| `--no-public-rpc` | disable anonymous RPC calls |  |
| `--allow-without-rls <SCHEMA.RELATION[,...]>` | relations signed-in users may reach without row-level security |  |
| `--no-allow-without-rls` | require row-level security on every relation again |  |
| `--public-read-cache <DURATION|off>` | cache canonical public reads and RPC calls at the edge (max 1h) |  |
| `--usage-reporting <on|off>` | report usage to the platform (on for new Data APIs) | one of `on` · `off` |
| `--shared-budget <POLICY>` | shared requests=N,window=DURATION[,claim=JWT_CLAIM], or off |  |
| `--monthly-caps <requests=N[,anonymous=N]|off>` | monthly owner caps; reached caps answer 429 until the next UTC month |  |
| `--aggregates <on|off>` | aggregate queries; on also enables the SQL deadline | one of `on` · `off` |
| `--query-shapes <on|off>` | log query shapes for data-api insights (on for new Data APIs) | one of `on` · `off` |
| `--engine-batching <on|off>` | send each request&#39;s database transaction in one round trip (on unless turned off) | one of `on` · `off` |
| `--pool <N|default>` | engine connections per instance, 1 to 8 (default 2) |  |
| `--server-key-concurrency <N|default>` | admission slots server keys may hold together (default: all but one) |  |
| `--server-key-rate-limit <N[,burst=M]|off>` | requests per second per server key; refusals answer 429 |  |
| `--mcp <on|off>` | let MCP agents read the data; each write needs approval | one of `on` · `off` |
| `--mcp-subject <SUBJECT>` | JWT subject MCP agents act as under row-level security |  |
| `--mcp-read-only` | MCP agents may only read |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | store settings without a fresh restart |  |

Restarts the runtime fresh.

### data-api usage

Show reported requests, rows and bytes with month-to-date totals

`gregale data-api usage [--since <DURATION>] [--granularity <hour|day>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | lookback such as 24h, 7d or 30d (default 7d, max 90d) |  |
| `--granularity <hour|day>` | bucket size (hour covers at most 48h) | one of `hour` · `day` |

Examples:

```sh
gregale data-api usage shop-data --since 30d
```

Per hour or per day.

### data-api live

Live reads: results that stay current over a realtime connection

#### data-api live enable

Enable live queries, usage reporting and a live-only endpoint

`gregale data-api live enable [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope of the Data API&#39;s database binding (also --scope) |  |
| `--no-restart` | store settings without a fresh restart |  |

Examples:

```sh
gregale data-api live enable shop-data
```

Creates a live-only realtime endpoint.

#### data-api live status

Show what live reads need and the WebSocket URL

`gregale data-api live status [--env <SCOPE>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope of the Data API&#39;s database binding (also --scope) |  |

### data-api import

Load a CSV, JSON or NDJSON file into a table

`gregale data-api import [--format <csv|json|ndjson>] [--dry-run] [--upsert-on <COL[,...]>] [--resume] [--as <SUBJECT>] [--server-key-env <ENV>] [--migration-app <APP>] [--env <SCOPE>] [--wait-timeout <DURATION>] <name> <[schema.]table> <file>`

| Flag | Meaning | |
|---|---|---|
| `--format <csv|json|ndjson>` | input format (default: from the file extension) | one of `csv` · `json` · `ndjson` |
| `--dry-run` | load in a transaction that rolls back and list every refused row |  |
| `--upsert-on <COL[,...]>` | unique columns to merge on; without it a duplicate fails |  |
| `--resume` | continue after the last committed line |  |
| `--as <SUBJECT>` | import under RLS as this subject through the Data API |  |
| `--server-key-env <ENV>` | variable holding the server key for --as (default GREGALE_DATA_API_SERVER_KEY) |  |
| `--migration-app <APP>` | app holding the migration binding, when not the Data API app |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--wait-timeout <DURATION>` | maximum time to wait for the tunnel to start |  |

Examples:

```sh
gregale data-api import shop-data orders orders.csv --dry-run
gregale data-api import shop-data orders orders.csv --upsert-on id
gregale data-api import shop-data notes notes.ndjson --as user_123
```

By default rows go in with COPY through the API&#39;s migration binding: any size, RLS not applied, one transaction per batch. A refused row stops the import at its line; fix the file and rerun with --resume.

--as SUBJECT sends rows through the Data API with the server key in --server-key-env, so the table&#39;s policies decide each row.

An empty CSV field and a missing JSON key are NULL; a quoted empty CSV field is an empty string.

### data-api move

Copy a Supabase project&#39;s database or any Postgres into a Data API

`gregale data-api move [--db-url-env <ENV>] [--verify] [--since <STATE>] [--state <FILE>] [--users-file <FILE>] [--storage] [--project <REF|URL>] [--service-key-env <ENV>] [--server-key-env <ENV>] [--anon-key-env <ENV>] [--pg-bin <DIR>] [--migration-app <APP>] [--env <SCOPE>] [--wait-timeout <DURATION>] <supabase|postgres> <name>`

| Flag | Meaning | |
|---|---|---|
| `--db-url-env <ENV>` | variable holding the source&#39;s postgres:// URL (default GREGALE_MOVE_SOURCE_URL) |  |
| `--verify` | compare row counts and checksums with the source |  |
| `--since <STATE>` | merge source writes made since the copy this state file records |  |
| `--state <FILE>` | state file the copy writes (default gregale-move-NAME-SCOPE.json) |  |
| `--users-file <FILE>` | where a Supabase move writes Auth users for auth import |  |
| `--storage` | copy Supabase Storage files into the Data API&#39;s file storage |  |
| `--project <REF|URL>` | Supabase project ref or API URL (with --storage) |  |
| `--service-key-env <ENV>` | variable holding the Supabase service-role key (default SUPABASE_SERVICE_ROLE_KEY) |  |
| `--server-key-env <ENV>` | variable holding a Data API server key (default GREGALE_DATA_API_SERVER_KEY) |  |
| `--anon-key-env <ENV>` | variable holding the Supabase anon key; --verify with --project compares reads |  |
| `--pg-bin <DIR>` | directory holding pg_dump and pg_restore |  |
| `--migration-app <APP>` | app holding the migration binding, when not the Data API app |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--wait-timeout <DURATION>` | maximum time to wait for the tunnel to start |  |

Examples:

```sh
GREGALE_MOVE_SOURCE_URL=postgres://... gregale data-api move supabase shop-data
gregale data-api move supabase shop-data --storage --project abcdefghijklmnopqrst
gregale data-api move supabase shop-data --verify
gregale data-api move supabase shop-data --since gregale-move-shop-data-default.json
```

Runs on your machine with pg_dump and pg_restore: the source URL (from --db-url-env) never reaches Gregale.

Copies schema, data and sequences under one snapshot in one transaction; public lands in api. Supabase policies get auth.uid(), auth.jwt() and auth.role() that read Data API claims, and service_role keeps full access.

Anything it cannot carry over exactly (a policy for another role, a foreign key to auth.users) is listed, not guessed.

Then --verify compares every table; --since STATE merges source writes made after the copy before you switch traffic.

### data-api keys

Show the URL and publishable key supabase-js needs

`gregale data-api keys [--rotate] [--auth <APP>] [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--rotate` | create the publishable key, or replace it |  |
| `--auth <APP>` | serve this Gregale Auth app at URL/auth/v1 for supabase-js |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | store settings without a fresh restart |  |

Examples:

```sh
gregale data-api keys shop-data
gregale data-api keys shop-data --rotate
gregale data-api keys shop-data --auth shop-auth
```

The publishable key is not a secret: it grants what a request without a token gets. createClient(URL, KEY) works unchanged; sign-in goes through URL/auth/v1 when an Auth app is set.

### data-api server-key

Manage server keys for trusted backends (RLS still applies)

#### data-api server-key create

Generate a key, store its hash in a free slot and show the key once

`gregale data-api server-key create [--read-only] [--relations <SCHEMA.RELATION[,...]>] [--rpcs <SCHEMA.FUNCTION[,...]>] [--no-subjects] [--replace-oldest] [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--read-only` | allow only GET and HEAD; RPCs need --rpcs |  |
| `--relations <SCHEMA.RELATION[,...]>` | relations the key may use, including embeddings |  |
| `--rpcs <SCHEMA.FUNCTION[,...]>` | approved RPCs the key may call |  |
| `--no-subjects` | refuse X-Gregale-Subject |  |
| `--replace-oldest` | replace the older slot when both are in use |  |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | store the hash without a fresh restart |  |

#### data-api server-key list

Show which key slots are in use

`gregale data-api server-key list [--env <SCOPE>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--env <SCOPE>` | environment scope (also --scope) |  |

#### data-api server-key revoke

Remove a key slot

`gregale data-api server-key revoke --slot <a|b|all> [--env <SCOPE>] [--no-restart] <name>`

| Flag | Meaning | |
|---|---|---|
| `--slot <a|b|all>` | slot to revoke | required; one of `a` · `b` · `all` |
| `--env <SCOPE>` | environment scope (also --scope) |  |
| `--no-restart` | remove the hash without a fresh restart |  |

### data-api types

Generate TypeScript types or Python/Go clients from the contract

`gregale data-api types [--output <FILE>] [--check] [--snapshot] [--validators] [--language <LANGUAGE>] [--numeric-mode <MODE>] [--package <NAME>] [--snapshot-file <FILE>] [--timeout <DURATION>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--output <FILE>` | generated TypeScript, Python, Go or snapshot output |  |
| `--check` | fail if the output file is stale |  |
| `--snapshot` | export a JSON baseline for data-api diff |  |
| `--validators` | include typed runtime table and RPC argument validators |  |
| `--language <LANGUAGE>` | client language (default typescript) | one of `typescript` · `python` · `go` |
| `--numeric-mode <MODE>` | TypeScript JSON numbers: number, lossless decimal strings, or exact tagged numbers | one of `number` · `lossless` · `exact` |
| `--package <NAME>` | Go package name (default gregaledata) |  |
| `--snapshot-file <FILE>` | render Python or Go from a saved snapshot without contacting the API |  |
| `--timeout <DURATION>` | task wait deadline (default 2m) |  |

Examples:

```sh
gregale data-api types shop-data --language python --output shop_data.py
gregale data-api types --snapshot-file contract.json --language go --package shopdata --output shopdata/client.go
```

### data-api health

Check current Data API health and recent request failures

`gregale data-api health [--since <DURATION|RFC3339>] [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION|RFC3339>` | retained request log window (default 15m) |  |
| `--timeout <DURATION>` | entire report deadline (default 30s, maximum 1h) |  |

Examples:

```sh
gregale data-api health notes-data
gregale --json data-api health notes-data --since 15m
```

### data-api diagnostics

Summarize retained request logs and look up request IDs

`gregale data-api diagnostics [--file <FILE>] [--since <DURATION|RFC3339>] [--release <ID>] [--request-id <UUID>] [--sort <requests|p95|errors>] [--timeout <DURATION>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--file <FILE>` | saved runtime NDJSON or JSON log envelopes; omit the app name |  |
| `--since <DURATION|RFC3339>` | request time lower bound (for example 15m) |  |
| `--release <ID>` | restrict hosted logs to a deployment (also --deployment) |  |
| `--request-id <UUID>` | look up one gateway-generated request ID |  |
| `--sort <requests|p95|errors>` | query shape ranking (default requests; p95 uses gateway latency) |  |
| `--timeout <DURATION>` | read deadline (default 2m, maximum 1h) |  |

Examples:

```sh
gregale --json data-api diagnostics notes-data --since 15m
gregale data-api diagnostics --file request-logs.ndjson
```

### data-api status

Inspect serving contracts and durable refresh state

`gregale data-api status [--baseline <FILE>] [--access-token-env <ENV>] [--refresh-token-env <ENV>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--baseline <FILE>` | optional JSON snapshot to compare with the serving contract |  |
| `--access-token-env <ENV>` | application JWT environment variable |  |
| `--refresh-token-env <ENV>` | optional private refresh token environment variable |  |

Examples:

```sh
gregale --json data-api status notes-data
```

### data-api sync

Run migrations, refresh the API, export types and check the client

`gregale data-api sync [--init] [--role <LOGIN>] [--runtime-directory <DIR>] [--check] [--resume-only] [--config <FILE>] [--timeout <DURATION>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--init` | generate a coordinated workflow without executing it |  |
| `--role <LOGIN>` | serving binding login for --init |  |
| `--runtime-directory <DIR>` | owner tooling directory for --init |  |
| `--check` | check coordinated setup without pausing, migrating or restarting |  |
| `--resume-only` | reverify an owned paused refresh without rerunning migrations |  |
| `--config <FILE>` | JSON workflow with output, migrate and check argument arrays |  |
| `--timeout <DURATION>` | entire workflow deadline (default 20m, maximum 1h) |  |

Examples:

```sh
gregale data-api sync notes-data --config data-api.json
```

Run an existing workflow with gregale data-api sync --config &lt;FILE&gt; &lt;name&gt;. Use --init to generate its configuration first.


## ai

Configure the AI gateway

`gregale ai [<subcommand>]`

Examples:

```sh
gregale ai policy <integration-id> --provider anthropic --daily-tokens 2000000 --daily-cost 25 --request-log on
gregale ai guardrails <integration-id> --app my-api --rpm 60 --models 'gpt-4o-mini,o3*' --max-output-tokens 2048
gregale ai prices set <integration-id> --price model=gpt-4o-mini,input=0.15,cached=0.075,output=0.60
gregale ai usage <integration-id> --date 2026-10-11
gregale ai policy <integration-id> --user-daily-tokens 200000 --user-daily-cost 2
gregale ai users <integration-id> --limit 20
gregale ai users export <integration-id> --since 2026-10-01 > ai-users.csv
gregale ai customers <integration-id> --customer ref:acme
gregale ai policy <integration-id> --customer-daily-tokens 500000 --customer-daily-cost 5
gregale ai customer-limits <integration-id> --set ref:acme:tokens=2000000 --set ref:acme:cost=20
gregale ai catalog openai --model gpt-4o-mini
gregale ai routes create --name chat --format openai --target <openai-id> --target <anthropic-id>:claude-sonnet-4
gregale ai routes canary <route-id> --position 2 --percent 10 --max-latency-increase 50
gregale ai routes compare <route-id> --position 2 --judge <openai-id>:gpt-4o-mini --budget 0.50 --fixture 'Summarize our refund policy.'
gregale ai routes canary <route-id> --position 2 --comparison <comparison-id>
gregale ai routes set <route-id> --target <openai-id> --target <anthropic-id>:claude-sonnet-4-5 --strategy latency
gregale ai content-policy <integration-id> --moderation block --moderation-kind classifier --moderation-integration <id> --moderation-model gpt-5-nano --moderation-categories prompt_injection,harassment
printf '%s\n' "$SECOND_KEY" | gregale ai keys add <integration-id> --label second --from-stdin
gregale ai logs <integration-id> --limit 20
gregale ai tags <integration-id> --key feature
gregale ai tags export <integration-id> --since 2026-10-01 --until 2026-10-31 --key customer > ai-tags.csv
gregale ai tag-limits <integration-id> --set feature=search:20
gregale ai traces <integration-id> --limit 20
gregale ai traces <integration-id> <trace-id>
gregale ai policy <integration-id> --trace-max-calls 50 --trace-max-cost 2 --trace-max-repeated-tool-calls 3
gregale ai policy <integration-id> --request-log-content on --online-eval-percent 5 --online-eval-judge <openai-id> --online-eval-model gpt-5-mini --quality-alerts on
gregale ai policy <integration-id> --semantic-cache on --semantic-embedding-integration <openai-id> --semantic-embedding-model text-embedding-3-small
gregale ai feedback <integration-id> <call-id> --bad --label wrong_answer
gregale ai quality-alert list <integration-id>
gregale ai logs show <integration-id> <request-id>
gregale ai content-policy <integration-id> --email redact --secrets block --block-term 'Project Falcon'
gregale ai content-policy <integration-id> --response-email redact --response-secrets block --response-terms block --response-moderation flag
gregale ai replay <integration-id> <request-id> --target <anthropic-id>:claude-sonnet-4-5 --target <openai-id>:gpt-4o-mini
gregale ai evaluate <route-id> --position 2 --judge <openai-id> --judge-model gpt-5 --canary-percent 10
gregale ai tokens create --app my-api --name laptop --expires-in-hours 24
```

### ai quality-alert

List an integration&#39;s AI quality drift alerts, newest first

#### ai quality-alert list

List an integration&#39;s AI quality drift alerts, newest first

`gregale ai quality-alert list [--limit <N>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | alerts to show, 1 to 100 |  |

### ai content-policy

Show or set content guardrails for requests and responses

`gregale ai content-policy [get|set] [--email <ACTION>] [--payment-card <ACTION>] [--iban <ACTION>] [--secrets <ACTION>] [--block-term <TERM>] [--clear-terms] [--moderation <ACTION>] [--moderation-kind <KIND>] [--moderation-integration <ID>] [--moderation-model <MODEL>] [--moderation-categories <LIST>] [--moderation-on-error <allow|block>] [--response-email <ACTION>] [--response-payment-card <ACTION>] [--response-iban <ACTION>] [--response-secrets <ACTION>] [--response-terms <off|block>] [--response-moderation <ACTION>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--email <ACTION>` | e-mail addresses | one of `off` · `redact` · `block` |
| `--payment-card <ACTION>` | payment card numbers | one of `off` · `redact` · `block` |
| `--iban <ACTION>` | IBANs | one of `off` · `redact` · `block` |
| `--secrets <ACTION>` | API keys, tokens and private keys | one of `off` · `redact` · `block` |
| `--block-term <TERM>` | block requests containing this term, ignoring case (repeat) |  |
| `--clear-terms` | remove every blocked term first |  |
| `--moderation <ACTION>` | check requests with a model: off, flag or block | one of `off` · `flag` · `block` |
| `--moderation-kind <KIND>` | openai_moderation or classifier | one of `openai_moderation` · `classifier` |
| `--moderation-integration <ID>` | the AI integration that runs the check |  |
| `--moderation-model <MODEL>` | the check&#39;s model (required for classifier) |  |
| `--moderation-categories <LIST>` | comma-separated categories to check |  |
| `--moderation-on-error <allow|block>` | when the check fails | one of `allow` · `block` |
| `--response-email <ACTION>` | e-mail addresses in responses | one of `off` · `redact` · `block` |
| `--response-payment-card <ACTION>` | payment card numbers in responses | one of `off` · `redact` · `block` |
| `--response-iban <ACTION>` | IBANs in responses | one of `off` · `redact` · `block` |
| `--response-secrets <ACTION>` | API keys, tokens and private keys in responses | one of `off` · `redact` · `block` |
| `--response-terms <off|block>` | block responses containing a blocked term | one of `off` · `block` |
| `--response-moderation <ACTION>` | check responses with the moderation check | one of `off` · `flag` · `block` |

Redacts or blocks e-mail, cards, IBANs and secrets, and blocks terms. Flags you omit keep their values.

#### ai content-policy get

Show or set content guardrails for requests and responses

`gregale ai content-policy get [--email <ACTION>] [--payment-card <ACTION>] [--iban <ACTION>] [--secrets <ACTION>] [--block-term <TERM>] [--clear-terms] [--moderation <ACTION>] [--moderation-kind <KIND>] [--moderation-integration <ID>] [--moderation-model <MODEL>] [--moderation-categories <LIST>] [--moderation-on-error <allow|block>] [--response-email <ACTION>] [--response-payment-card <ACTION>] [--response-iban <ACTION>] [--response-secrets <ACTION>] [--response-terms <off|block>] [--response-moderation <ACTION>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--email <ACTION>` | e-mail addresses | one of `off` · `redact` · `block` |
| `--payment-card <ACTION>` | payment card numbers | one of `off` · `redact` · `block` |
| `--iban <ACTION>` | IBANs | one of `off` · `redact` · `block` |
| `--secrets <ACTION>` | API keys, tokens and private keys | one of `off` · `redact` · `block` |
| `--block-term <TERM>` | block requests containing this term, ignoring case (repeat) |  |
| `--clear-terms` | remove every blocked term first |  |
| `--moderation <ACTION>` | check requests with a model: off, flag or block | one of `off` · `flag` · `block` |
| `--moderation-kind <KIND>` | openai_moderation or classifier | one of `openai_moderation` · `classifier` |
| `--moderation-integration <ID>` | the AI integration that runs the check |  |
| `--moderation-model <MODEL>` | the check&#39;s model (required for classifier) |  |
| `--moderation-categories <LIST>` | comma-separated categories to check |  |
| `--moderation-on-error <allow|block>` | when the check fails | one of `allow` · `block` |
| `--response-email <ACTION>` | e-mail addresses in responses | one of `off` · `redact` · `block` |
| `--response-payment-card <ACTION>` | payment card numbers in responses | one of `off` · `redact` · `block` |
| `--response-iban <ACTION>` | IBANs in responses | one of `off` · `redact` · `block` |
| `--response-secrets <ACTION>` | API keys, tokens and private keys in responses | one of `off` · `redact` · `block` |
| `--response-terms <off|block>` | block responses containing a blocked term | one of `off` · `block` |
| `--response-moderation <ACTION>` | check responses with the moderation check | one of `off` · `flag` · `block` |

Redacts or blocks e-mail, cards, IBANs and secrets, and blocks terms. Flags you omit keep their values.

#### ai content-policy set

Show or set content guardrails for requests and responses

`gregale ai content-policy set [--email <ACTION>] [--payment-card <ACTION>] [--iban <ACTION>] [--secrets <ACTION>] [--block-term <TERM>] [--clear-terms] [--moderation <ACTION>] [--moderation-kind <KIND>] [--moderation-integration <ID>] [--moderation-model <MODEL>] [--moderation-categories <LIST>] [--moderation-on-error <allow|block>] [--response-email <ACTION>] [--response-payment-card <ACTION>] [--response-iban <ACTION>] [--response-secrets <ACTION>] [--response-terms <off|block>] [--response-moderation <ACTION>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--email <ACTION>` | e-mail addresses | one of `off` · `redact` · `block` |
| `--payment-card <ACTION>` | payment card numbers | one of `off` · `redact` · `block` |
| `--iban <ACTION>` | IBANs | one of `off` · `redact` · `block` |
| `--secrets <ACTION>` | API keys, tokens and private keys | one of `off` · `redact` · `block` |
| `--block-term <TERM>` | block requests containing this term, ignoring case (repeat) |  |
| `--clear-terms` | remove every blocked term first |  |
| `--moderation <ACTION>` | check requests with a model: off, flag or block | one of `off` · `flag` · `block` |
| `--moderation-kind <KIND>` | openai_moderation or classifier | one of `openai_moderation` · `classifier` |
| `--moderation-integration <ID>` | the AI integration that runs the check |  |
| `--moderation-model <MODEL>` | the check&#39;s model (required for classifier) |  |
| `--moderation-categories <LIST>` | comma-separated categories to check |  |
| `--moderation-on-error <allow|block>` | when the check fails | one of `allow` · `block` |
| `--response-email <ACTION>` | e-mail addresses in responses | one of `off` · `redact` · `block` |
| `--response-payment-card <ACTION>` | payment card numbers in responses | one of `off` · `redact` · `block` |
| `--response-iban <ACTION>` | IBANs in responses | one of `off` · `redact` · `block` |
| `--response-secrets <ACTION>` | API keys, tokens and private keys in responses | one of `off` · `redact` · `block` |
| `--response-terms <off|block>` | block responses containing a blocked term | one of `off` · `block` |
| `--response-moderation <ACTION>` | check responses with the moderation check | one of `off` · `flag` · `block` |

Redacts or blocks e-mail, cards, IBANs and secrets, and blocks terms. Flags you omit keep their values.

### ai tag-limit

get · set

#### ai tag-limit get

Show or change per-tag daily cost limits (unchanged limits are kept)

`gregale ai tag-limit get [--set <SPEC>] [--remove <TAG>] [--clear] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--set <SPEC>` | cap a tag&#39;s UTC-day cost: key=value:USD (repeat) |  |
| `--remove <TAG>` | remove a tag&#39;s limit (repeat) |  |
| `--clear` | remove every limit before applying --set |  |

#### ai tag-limit set

Show or change per-tag daily cost limits (unchanged limits are kept)

`gregale ai tag-limit set [--set <SPEC>] [--remove <TAG>] [--clear] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--set <SPEC>` | cap a tag&#39;s UTC-day cost: key=value:USD (repeat) |  |
| `--remove <TAG>` | remove a tag&#39;s limit (repeat) |  |
| `--clear` | remove every limit before applying --set |  |

### ai customer-limit

get · set

#### ai customer-limit get

Show or change customers&#39; own daily AI limits

`gregale ai customer-limit get [--set <SPEC>] [--remove <CUSTOMER>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--set <SPEC>` | give a customer its own UTC-day limit: CUSTOMER:tokens=N or CUSTOMER:cost=USD (repeat) |  |
| `--remove <CUSTOMER>` | remove a customer&#39;s own limits: tenant UUID or ref:EXTERNAL_REF (repeat) |  |

A customer&#39;s own limit replaces the integration&#39;s --customer-daily-tokens or --customer-daily-cost; unchanged kinds are kept.

#### ai customer-limit set

Show or change customers&#39; own daily AI limits

`gregale ai customer-limit set [--set <SPEC>] [--remove <CUSTOMER>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--set <SPEC>` | give a customer its own UTC-day limit: CUSTOMER:tokens=N or CUSTOMER:cost=USD (repeat) |  |
| `--remove <CUSTOMER>` | remove a customer&#39;s own limits: tenant UUID or ref:EXTERNAL_REF (repeat) |  |

A customer&#39;s own limit replaces the integration&#39;s --customer-daily-tokens or --customer-daily-cost; unchanged kinds are kept.

### ai app-limit

Set or clear one app&#39;s own daily AI token limit

`gregale ai app-limit [get|set] --app <slug> --daily-tokens <N> <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | bound app slug | required |
| `--daily-tokens <N>` | token limit, or none | required |

#### ai app-limit get

Set or clear one app&#39;s own daily AI token limit

`gregale ai app-limit get --app <slug> --daily-tokens <N> <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | bound app slug | required |
| `--daily-tokens <N>` | token limit, or none | required |

#### ai app-limit set

Set or clear one app&#39;s own daily AI token limit

`gregale ai app-limit set --app <slug> --daily-tokens <N> <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | bound app slug | required |
| `--daily-tokens <N>` | token limit, or none | required |

### ai integration

list · delete

#### ai integration list

List AI integrations, or remove one (rm)

`gregale ai integration list [--yes] <list|rm> [<integration-id>]`

| Flag | Meaning | |
|---|---|---|
| `--yes` | rm: remove without asking |  |

Examples:

```sh
gregale ai integration list list
gregale ai integration list rm <integration-id> --yes
```

#### ai integration delete

List AI integrations, or remove one (rm)

`gregale ai integration delete [--yes] <list|rm> [<integration-id>]`

| Flag | Meaning | |
|---|---|---|
| `--yes` | rm: remove without asking |  |

Examples:

```sh
gregale ai integration delete rm <integration-id> --yes
```

### ai request-policy

Show or set an AI integration&#39;s rate, concurrency and timeout

`gregale ai request-policy [get|set] [--rate <N>] [--burst <N>] [--max-in-flight <N>] [--timeout <SECONDS>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--rate <N>` | calls per second |  |
| `--burst <N>` | calls above the rate allowed at once |  |
| `--max-in-flight <N>` | calls in flight at once |  |
| `--timeout <SECONDS>` | seconds to wait for a response&#39;s headers |  |

Flags you omit keep their values. The timeout bounds the wait for a response&#39;s headers; a streamed answer may take longer.

#### ai request-policy get

Show or set an AI integration&#39;s rate, concurrency and timeout

`gregale ai request-policy get [--rate <N>] [--burst <N>] [--max-in-flight <N>] [--timeout <SECONDS>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--rate <N>` | calls per second |  |
| `--burst <N>` | calls above the rate allowed at once |  |
| `--max-in-flight <N>` | calls in flight at once |  |
| `--timeout <SECONDS>` | seconds to wait for a response&#39;s headers |  |

Flags you omit keep their values. The timeout bounds the wait for a response&#39;s headers; a streamed answer may take longer.

#### ai request-policy set

Show or set an AI integration&#39;s rate, concurrency and timeout

`gregale ai request-policy set [--rate <N>] [--burst <N>] [--max-in-flight <N>] [--timeout <SECONDS>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--rate <N>` | calls per second |  |
| `--burst <N>` | calls above the rate allowed at once |  |
| `--max-in-flight <N>` | calls in flight at once |  |
| `--timeout <SECONDS>` | seconds to wait for a response&#39;s headers |  |

Flags you omit keep their values. The timeout bounds the wait for a response&#39;s headers; a streamed answer may take longer.

### ai policy

Set the AI provider and token or cost limits

`gregale ai policy [--provider <PROVIDER>] [--daily-tokens <N>] [--daily-cost <USD>] [--monthly-cost <USD>] [--request-log <on|off>] [--request-log-content <on|off>] [--user-daily-tokens <N>] [--user-daily-cost <USD>] [--customer-daily-tokens <N>] [--customer-daily-cost <USD>] [--log-export <on|off>] [--allow-unmetered <on|off>] [--prompt-cache <on|off>] [--trace-max-calls <N>] [--trace-max-cost <USD>] [--trace-max-repeated-tool-calls <N>] [--online-eval-percent <N>] [--online-eval-judge <ID>] [--online-eval-model <MODEL>] [--online-eval-rubric <TEXT>] [--quality-alerts <on|off>] [--semantic-cache <on|off>] [--semantic-threshold <N>] [--semantic-embedding-integration <ID>] [--semantic-embedding-model <MODEL>] [--semantic-share-users <on|off>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--provider <PROVIDER>` | AI provider | one of `openai` · `anthropic` · `gemini` · `azure_openai` · `bedrock` · `vertex` · `off` |
| `--daily-tokens <N>` | UTC-day input+output token limit, or none |  |
| `--daily-cost <USD>` | UTC-day cost limit in USD, or none |  |
| `--monthly-cost <USD>` | calendar-month cost limit in USD, or none |  |
| `--request-log <on|off>` | log per-call metadata for 7 days | one of `on` · `off` |
| `--request-log-content <on|off>` | also keep the first 32 KiB of each logged call&#39;s bodies for 3 days | one of `on` · `off` |
| `--user-daily-tokens <N>` | each end user&#39;s UTC-day token limit (X-Gregale-AI-User), or none |  |
| `--user-daily-cost <USD>` | each end user&#39;s UTC-day cost limit in USD, or none |  |
| `--customer-daily-tokens <N>` | each customer&#39;s UTC-day token limit, or none |  |
| `--customer-daily-cost <USD>` | each customer&#39;s UTC-day cost limit in USD, or none |  |
| `--log-export <on|off>` | send each app call&#39;s metadata to the app&#39;s log drains | one of `on` · `off` |
| `--allow-unmetered <on|off>` | let through calls the gateway cannot meter (realtime client secrets, vector stores, fine-tuning), outside the caps | one of `on` · `off` |
| `--prompt-cache <on|off>` | add prompt-cache breakpoints to Claude requests that carry none: after a repeated system prompt or tools, and after a continuing conversation | one of `on` · `off` |
| `--trace-max-calls <N>` | calls each AI trace (X-Gregale-AI-Trace or traceparent) may make, or none |  |
| `--trace-max-cost <USD>` | cost each AI trace may reach in USD, or none |  |
| `--trace-max-repeated-tool-calls <N>` | consecutive calls of a trace that may request the same tools with the same arguments, or none |  |
| `--online-eval-percent <N>` | share of answered app calls a judge model scores from 1 to 5 (needs --request-log-content on), or none |  |
| `--online-eval-judge <ID>` | the AI integration that runs the judge model |  |
| `--online-eval-model <MODEL>` | the judge model |  |
| `--online-eval-rubric <TEXT>` | what a good answer does for this app, up to 1,000 bytes, or none |  |
| `--quality-alerts <on|off>` | alert bound apps when a model&#39;s quality drifts from its previous 7 days | one of `on` · `off` |
| `--semantic-cache <on|off>` | answer calls whose last user turn means the same as a cached call&#39;s (Pro and Scale; needs the response cache) | one of `on` · `off` |
| `--semantic-threshold <N>` | cosine similarity a semantic hit needs, 0.85 to 0.99 (default 0.95) |  |
| `--semantic-embedding-integration <ID>` | the OpenAI or Gemini integration that embeds calls on its own key |  |
| `--semantic-embedding-model <MODEL>` | the embedding model, for example text-embedding-3-small |  |
| `--semantic-share-users <on|off>` | let different end users (X-Gregale-AI-User) share answers | one of `on` · `off` |

Flags you omit keep their values.

### ai tags

Show one UTC day&#39;s AI usage by tag, or export a day range

`gregale ai tags [--date <YYYY-MM-DD>] [--key <KEY>] [--limit <N>] [--since <YYYY-MM-DD>] [--until <YYYY-MM-DD>] [--format <FORMAT>] [export] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--date <YYYY-MM-DD>` | UTC day within the last 31 days (default today) |  |
| `--key <KEY>` | show or export only this tag key&#39;s tags |  |
| `--limit <N>` | tags to show, 1 to 1000 |  |
| `--since <YYYY-MM-DD>` | export: first UTC day within the last 31 days (default today) (also --from) |  |
| `--until <YYYY-MM-DD>` | export: last UTC day (default today) (also --to) |  |
| `--format <FORMAT>` | export: csv (default) or ndjson | one of `csv` · `ndjson` |

Tags come from the X-Gregale-AI-Tags header, each with its limit. Export with: tags export &lt;integration-id&gt;.

### ai traces

List an integration&#39;s AI traces, newest first, or show one trace

`gregale ai traces [--app <ID>] [--user <ID>] [--limit <N>] <integration-id> [trace-id]`

| Flag | Meaning | |
|---|---|---|
| `--app <ID>` | only traces whose first call came from this app (UUID) |  |
| `--user <ID>` | only traces whose first call named this end user |  |
| `--limit <N>` | traces to show, 1 to 200 |  |

Pass a trace ID after the integration ID to show that trace&#39;s calls.

### ai feedback

Rate a logged AI call by its X-Gregale-AI-Call ID

`gregale ai feedback [--good] [--bad] [--label <LABEL>] <integration-id> <call-id>`

| Flag | Meaning | |
|---|---|---|
| `--good` | rate the call good |  |
| `--bad` | rate the call bad |  |
| `--label <LABEL>` | a short label such as wrong_answer |  |

### ai deployments

List an app&#39;s AI gateway calls, errors and cost per deployment

`gregale ai deployments [--app <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to linked project app) |  |

Covers the last 14 days, including flagged answers and cost per call.

### ai guardrails

Set an app&#39;s per-minute limits, model allow-list and output cap

`gregale ai guardrails --app <slug> [--rpm <N>] [--tpm <N>] [--models <LIST>] [--max-output-tokens <N>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | bound app slug | required |
| `--rpm <N>` | admitted calls per UTC minute, or none |  |
| `--tpm <N>` | tokens per UTC minute, or none |  |
| `--models <LIST>` | comma-separated models or prefixes ending in *, or none |  |
| `--max-output-tokens <N>` | per-request output-token ceiling, or none |  |

Flags you omit keep their values.

### ai prices

Show the price list, or replace it with prices set

`gregale ai prices [--price <SPEC>] [set] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--price <SPEC>` | model=PREFIX,input=USD,output=USD[,cached=USD][,cache-write=USD][,input-image=USD][,output-image=USD] per million tokens, [,image=USD] per image, [,audio-minute=USD] per minute, [,characters=USD] per million characters, [,video-second=USD] per second of video, with model=&lt;model&gt;@&lt;resolution&gt; for one resolution, [,web-search=USD] [,file-search=USD] per use, [,code-session-gb=USD] per GB container session, [,input-audio=USD][,cached-audio=USD][,output-audio=USD] per million audio tokens, [,cache-write-1h=USD] per million one-hour cache-write tokens, [,long-context=TOKENS:IN%:OUT%] to scale prices above a prompt size, such as 200000:200:150 (repeat; none clears) |  |

Replace with: prices set &lt;integration-id&gt; --price ...

### ai catalog

Show built-in prices for models missing from a price list

`gregale ai catalog [--model <NAME>] <provider>`

| Flag | Meaning | |
|---|---|---|
| `--model <NAME>` | show only the entry that prices this model |  |

### ai usage

Show one UTC day of token usage and cost by caller and model

`gregale ai usage [--date <YYYY-MM-DD>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--date <YYYY-MM-DD>` | UTC day within the last 90 days |  |

### ai users

Show one UTC day of usage by end user, or export a day range

`gregale ai users [--date <YYYY-MM-DD>] [--user <ID>] [--limit <N>] [--since <YYYY-MM-DD>] [--until <YYYY-MM-DD>] [--format <csv|ndjson>] [export] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--date <YYYY-MM-DD>` | UTC day within the last 31 days |  |
| `--user <ID>` | show only this end user |  |
| `--limit <N>` | end users to show, 1 to 1000 |  |
| `--since <YYYY-MM-DD>` | export: first UTC day within the last 31 days (default today) (also --from) |  |
| `--until <YYYY-MM-DD>` | export: last UTC day (default today) (also --to) |  |
| `--format <csv|ndjson>` | export format | one of `csv` · `ndjson` |

End users come from the X-Gregale-AI-User header, most expensive first.

### ai customers

Show one UTC day of usage by customer (platform tenant)

`gregale ai customers [--date <YYYY-MM-DD>] [--customer <CUSTOMER>] [--limit <N>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--date <YYYY-MM-DD>` | UTC day within the last 90 days |  |
| `--customer <CUSTOMER>` | show only this customer: tenant UUID or ref:EXTERNAL_REF |  |
| `--limit <N>` | customers to show, 1 to 1000 |  |

Customers come from the X-Gregale-AI-Customer header, most expensive first.

### ai routes

Manage AI routes, compare two targets, run a model canary, or show target stats

`gregale ai routes [--name <NAME>] [--format <FORMAT>] [--target <TARGET>] [--strategy <STRATEGY>] [--weights <70,30>] [--max-ttfb-ms <N>] [--position <N>] [--percent <N>] [--max-error-increase <N>] [--max-latency-increase <N>] [--min-calls <N>] [--window <N>] [--max-cost-increase <N>] [--max-flagged-increase <N>] [--comparison <ID>] [--judge <TARGET>] [--budget <USD>] [--fixture <TEXT>] [--fixture-file <PATH>] [--app <SLUG>] [--capture <ID>] [--feature <NAME>] [--capture-model <MODEL>] [--model <MODEL>] [--max-loss-rate <N>] [--require-json] [--expect <KEY=JSON>] [--approve <QUOTE>] [--yes] [--no-wait] [--timeout <duration>] <list|create|set|rm|canary|compare|stats> [<route-id>] [status|promote|stop|show] [<comparison-id>]`

| Flag | Meaning | |
|---|---|---|
| `--name <NAME>` | route name for create |  |
| `--format <FORMAT>` | route format for create: native or openai (translates OpenAI chat completions) | one of `native` · `openai` |
| `--target <TARGET>` | &lt;integration-id&gt;[:&lt;model&gt;] in fallback order (repeat) |  |
| `--strategy <STRATEGY>` | first-target choice for create or set: ordered, weighted, latency or cost | one of `ordered` · `weighted` · `latency` · `cost` |
| `--weights <70,30>` | a weighted route&#39;s target weights, 0 to 100, in target order |  |
| `--max-ttfb-ms <N>` | a cost route&#39;s latency target in milliseconds |  |
| `--position <N>` | canary: the route target (2 to 5) tried first |  |
| `--percent <N>` | canary: share of calls sent to it first, 1 to 50 |  |
| `--max-error-increase <N>` | canary: roll back past this many error-rate points worse (default 5) |  |
| `--max-latency-increase <N>` | canary: roll back past this many percent slower time to first byte |  |
| `--min-calls <N>` | canary: calls needed before judging (default 50) |  |
| `--window <N>` | canary: minutes of calls to judge (default 30) |  |
| `--max-cost-increase <N>` | canary: roll back past this many percent higher mean cost per call |  |
| `--max-flagged-increase <N>` | canary: roll back past this many flagged-rate points worse |  |
| `--comparison <ID>` | canary: start from this passed comparison, at 5% of calls |  |
| `--judge <TARGET>` | compare: &lt;integration-id&gt;:&lt;model&gt; that judges each pair of answers |  |
| `--budget <USD>` | compare: the most the run may cost, in US dollars |  |
| `--fixture <TEXT>` | compare: a user message sent to both targets (repeat) |  |
| `--fixture-file <PATH>` | compare: a file whose text is one fixture (repeat) |  |
| `--app <SLUG>` | compare: use this app&#39;s captured calls instead of fixtures |  |
| `--capture <ID>` | compare: a captured call from the eligible list (repeat) |  |
| `--feature <NAME>` | compare: only captures of this feature |  |
| `--capture-model <MODEL>` | compare: only captures answered by this model |  |
| `--model <MODEL>` | compare: the model for route targets that pin none |  |
| `--max-loss-rate <N>` | compare: pass when losses and errors are at most this percent of cases (default 0) |  |
| `--require-json` | compare: count a candidate answer that is not valid JSON as a loss |  |
| `--expect <KEY=JSON>` | compare: count a candidate answer as a loss unless its JSON key has this value (repeat) |  |
| `--approve <QUOTE>` | compare: run the comparison this quote was printed for |  |
| `--yes` | compare: run without reviewing the estimate; --budget still caps it |  |
| `--no-wait` | compare: print the queued comparison without waiting |  |
| `--timeout <duration>` | compare: how long to wait for the verdict (default 30m) |  |

List, create, update (set) or delete (rm) routes.

compare prints an estimate and a quote; run it again with --approve &lt;quote&gt; (or pass --yes) to spend up to --budget. A passed comparison can start a canary with canary --comparison &lt;id&gt;.

### ai keys

List, add or remove (rm) extra provider keys

`gregale ai keys [--label <LABEL>] [--from-stdin] <list|add|rm> <integration-id> [<key-id>]`

| Flag | Meaning | |
|---|---|---|
| `--label <LABEL>` | key label for add (required) |  |
| `--from-stdin` | read the key value from stdin for add (required) |  |

Examples:

```sh
echo "Bearer $OPENAI_KEY_2" | gregale ai keys add <integration-id> --label second --from-stdin
gregale ai keys rm <integration-id> <key-id>
```

add needs --label and --from-stdin, and reads the whole Authorization value from stdin, such as Bearer sk-...; rm takes the key ID that list prints.

### ai alerts

List budget alerts recorded at 80% and 100%

`gregale ai alerts [--limit <N>] <integration-id>`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | alerts to show, 1 to 100 |  |

### ai replay

Resend a captured call to other models and compare the results

`gregale ai replay [--target <TARGET>] [--no-wait] [--timeout <duration>] [show] <integration-id|replay-id> [<request-id>]`

| Flag | Meaning | |
|---|---|---|
| `--target <TARGET>` | &lt;integration-id&gt;[:&lt;model&gt;] to replay on (repeat, at most 5) |  |
| `--no-wait` | print the replay without waiting for results |  |
| `--timeout <duration>` | how long to wait for results (default 3m) |  |

Compares status, tokens, cost, latency and output across integrations or models, or shows a replay.

### ai evaluate

Judge a route target against its first target on captured calls

`gregale ai evaluate [--position <N>] [--judge <INTEGRATION>] [--judge-model <MODEL>] [--sample <N>] [--max-loss-rate <N>] [--canary-percent <N>] [--no-wait] [--timeout <duration>] [list|show] <route-id|evaluation-id>`

| Flag | Meaning | |
|---|---|---|
| `--position <N>` | the route target (2 to 5) to evaluate |  |
| `--judge <INTEGRATION>` | the AI integration whose model judges the answers |  |
| `--judge-model <MODEL>` | the judge model |  |
| `--sample <N>` | captured calls to replay, 1 to 50 (default 20) |  |
| `--max-loss-rate <N>` | pass when losses and errors are at most this percent of the sample (default 20) |  |
| `--canary-percent <N>` | start a canary with this share of calls when the evaluation passes |  |
| `--no-wait` | print the evaluation without waiting for its verdict |  |
| `--timeout <duration>` | how long to wait for the verdict (default 30m) |  |

Optionally starts a canary when the target passes; also lists and shows evaluations.

### ai prompts

Manage versioned prompts that apps call by name

`gregale ai prompts [--version <N>] [--live] [--name <NAME>] [--var <KEY=VALUE>] [--percent <N>] [--max-error-increase <N>] [--max-latency-increase <N>] [--min-calls <N>] [--window <N>] [--cases <FILE>] [--judge <INTEGRATION>] [--judge-model <MODEL>] [--max-loss-rate <N>] [--canary-percent <N>] [--no-wait] [--timeout <duration>] <list|get|push|diff|render|promote|rollback|canary|stats|evaluate|rm> [<name>|<file>] [<version>]`

| Flag | Meaning | |
|---|---|---|
| `--version <N>` | get or render: this version instead of the live one |  |
| `--live` | push: make the pushed version live |  |
| `--name <NAME>` | push: prompt name (default: the file&#39;s name field) |  |
| `--var <KEY=VALUE>` | render: a variable as key=value (repeat) |  |
| `--percent <N>` | canary: share of unpinned calls the version serves, 1 to 50 |  |
| `--max-error-increase <N>` | canary: roll back past this many error-rate points worse (default 5) |  |
| `--max-latency-increase <N>` | canary: roll back past this many percent slower time to first byte |  |
| `--min-calls <N>` | canary: calls needed before judging (default 50) |  |
| `--window <N>` | canary: minutes of calls to judge (default 30) |  |
| `--cases <FILE>` | evaluate: a JSON array, or JSON lines, of variable sets |  |
| `--judge <INTEGRATION>` | evaluate: the AI integration whose model judges the answers |  |
| `--judge-model <MODEL>` | evaluate: the judge model |  |
| `--max-loss-rate <N>` | evaluate: pass when losses and errors are at most this percent (default 20) |  |
| `--canary-percent <N>` | evaluate: start a canary with this share of calls when it passes |  |
| `--no-wait` | evaluate: print the evaluation without waiting for its verdict |  |
| `--timeout <duration>` | evaluate: how long to wait for the verdict (default 30m) |  |

Push a prompt file, diff and render versions, make one live, roll back, canary or evaluate a version.

### ai tokens

Manage tokens that let dev, CI or notebooks call the AI gateway

`gregale ai tokens [--app <SLUG>] [--name <NAME>] [--expires-in-hours <N>] [--integration <INTEGRATION>] <list|create|revoke> [<token-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | the app the token acts as |  |
| `--name <NAME>` | token name for create |  |
| `--expires-in-hours <N>` | token lifetime for create, 1 to 2160 (default 168) |  |
| `--integration <INTEGRATION>` | limit the token to this AI integration (repeat) |  |

List, create or revoke tokens; a token acts as the app.

### ai studies

Compare two AI routes by what an app&#39;s tasks cost and how they end (internal opt-in)

`gregale ai studies [--app <SLUG>] [--task-type <NAME>] [--control <ROUTE>] [--candidate <ROUTE>] [--min-completion <N>] [--min-quality <N>] [--max-p95-ms <N>] [--deadline-minutes <N>] [--status <STATUS>] [--quality <RESULT>] [--event <UUID>] <list|create|show|start|outcome> [<study-id>] [<task-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | the app whose tasks are measured |  |
| `--task-type <NAME>` | the one kind of task measured, such as support-reply |  |
| `--control <ROUTE>` | the AI route tasks use today |  |
| `--candidate <ROUTE>` | the AI route to compare with it |  |
| `--min-completion <N>` | lowest acceptable share of tasks completed, 1 to 100 percent |  |
| `--min-quality <N>` | lowest acceptable share of completed tasks passing their quality check, 1 to 100 percent |  |
| `--max-p95-ms <N>` | highest acceptable p95 time to complete a task, in milliseconds |  |
| `--deadline-minutes <N>` | how long to wait for a task&#39;s outcome, 1 to 10080 |  |
| `--status <STATUS>` | outcome: completed or failed | one of `completed` · `failed` |
| `--quality <RESULT>` | outcome: passed or failed, for a completed task | one of `passed` · `failed` |
| `--event <UUID>` | outcome: the event&#39;s UUID, so a retry is not a second report |  |

A study changes no traffic: your app starts each task, sends the task&#39;s AI calls to the route it is assigned with the trace it is given, and reports the outcome.

show prints both arms and a recommendation.

### ai task-canaries

Send a measured share of an app&#39;s tasks to a second AI route (internal opt-in)

`gregale ai task-canaries [--app <SLUG>] [--task-type <NAME>] [--control <ROUTE>] [--candidate <ROUTE>] [--min-completion <N>] [--min-quality <N>] [--max-p95-ms <N>] [--deadline-minutes <N>] [--release <ID>] [--prompt <ID>] [--prompt-version <N>] [--enrollment-minutes <N>] [--success-rule <NAME>] [--comparison <ID>] [--max-pass-loss <POINTS>] [--agent-receipt <RECEIPT>] [--eligible-per-day <N>] [--expected-completion <N>] [--quality-failures <N>] [--control-cost <USD>] [--candidate-cost <USD>] [--revision <N>] <list|plan|launch|show|promote|stop> [<canary-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | the app whose tasks are measured |  |
| `--task-type <NAME>` | the one kind of task measured, such as support-reply |  |
| `--control <ROUTE>` | the AI route tasks use today |  |
| `--candidate <ROUTE>` | the AI route to compare with it |  |
| `--min-completion <N>` | lowest acceptable share of tasks completed, 1 to 100 percent |  |
| `--min-quality <N>` | lowest acceptable share of completed tasks passing their quality check, 1 to 100 percent |  |
| `--max-p95-ms <N>` | highest acceptable p95 time to complete a task, in milliseconds |  |
| `--deadline-minutes <N>` | how long to wait for a task&#39;s outcome, 1 to 10080 |  |
| `--release <ID>` | the app&#39;s live production deployment the canary is pinned to (also --deployment) |  |
| `--prompt <ID>` | the managed prompt&#39;s ID; its live version must call the control route |  |
| `--prompt-version <N>` | the prompt&#39;s live version |  |
| `--enrollment-minutes <N>` | how long new tasks join the canary, 1 to 10080 |  |
| `--success-rule <NAME>` | a name for the rule your app uses to call a task completed |  |
| `--comparison <ID>` | launch: a passed model comparison of the two routes, as evidence |  |
| `--max-pass-loss <POINTS>` | launch: most percentage points of quality passes the candidate may lose |  |
| `--agent-receipt <RECEIPT>` | launch: the receipt of a passed agent rehearsal, where required |  |
| `--eligible-per-day <N>` | plan: tasks of this type the app starts per day |  |
| `--expected-completion <N>` | plan: share of tasks you expect to complete, 1 to 100 percent |  |
| `--quality-failures <N>` | plan: completed candidate tasks you expect to fail their quality check |  |
| `--control-cost <USD>` | plan: average AI cost of one control task in US dollars |  |
| `--candidate-cost <USD>` | plan: average AI cost of one candidate task in US dollars |  |
| `--revision <N>` | promote: the canary&#39;s revision in the review you are approving |  |

plan forecasts the sample and spend and starts nothing. launch is your approval to send measured tasks to the candidate route.

show prints the review; promote needs the --revision that review printed.

### ai dev

Issue expiring AI credentials for a laptop or CI, and pin CI fixture suites (internal opt-in)

`gregale ai dev [--app <SLUG>] [--name <NAME>] [--integration <ID>] [--environment <ENV>] [--model <MODEL>] [--budget <USD>] [--hours <N>] [--approve-preview] [--token-out <PRIVATE_FILE>] [--suite <NAME>] [--version <N>] [--file <PATH>] [--digest <SHA256>] <status|issue|revoke|approve|check> [<credential-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | the app the credential acts as |  |
| `--name <NAME>` | issue: credential name |  |
| `--integration <ID>` | issue: the AI integration the credential may call |  |
| `--environment <ENV>` | issue: development (default), production or preview | one of `development` · `production` · `preview` |
| `--model <MODEL>` | issue: a model the credential may call (repeat, at most 8) |  |
| `--budget <USD>` | issue: the most the credential may spend, in US dollars (at most 10) |  |
| `--hours <N>` | issue: lifetime, 1 to 168 hours (default 1) |  |
| `--approve-preview` | issue: approve live AI calls from this preview app |  |
| `--token-out <PRIVATE_FILE>` | issue: write the credential to this new private file instead of printing it |  |
| `--suite <NAME>` | approve, check: the fixture suite&#39;s name |  |
| `--version <N>` | approve, check: the suite version |  |
| `--file <PATH>` | approve, check: the fixture file to take the SHA-256 of |  |
| `--digest <SHA256>` | approve, check: the SHA-256 of the fixture file, in hex |  |

A credential is limited to one app, integration, environment, model list and budget, and is shown once.

approve pins a reviewed fixture file by its SHA-256; check fails when the file is no longer that version.

### ai logs

Page the opt-in AI request log, or show one call&#39;s bodies

`gregale ai logs [--limit <N>] [--before <TIME>] [show] <integration-id> [<request-id>]`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | calls to show, 1 to 200 |  |
| `--before <TIME>` | show calls before this RFC 3339 time |  |

Newest first.


## realtime

Manage realtime endpoints, channels and connections

`gregale realtime [<subcommand>]`

### realtime drain

Close a bounded, filtered set of live connections

`gregale realtime drain [status] --reason <TEXT> [--channel <CHANNEL>] [--principal <PRINCIPAL>] [--connection-id <ID>] [--limit <N>] [--dry-run] [--allow-partial] [--wait] [--timeout <DURATION>] <app> <endpoint-id>`

| Flag | Meaning | |
|---|---|---|
| `--reason <TEXT>` | required audit reason | required |
| `--channel <CHANNEL>` | only connections subscribed to this channel |  |
| `--principal <PRINCIPAL>` | only connections for this principal |  |
| `--connection-id <ID>` | select a specific connection; repeat up to 100 times |  |
| `--limit <N>` | maximum connections to select (1-1000) |  |
| `--dry-run` | preview without closing connections |  |
| `--allow-partial` | allow the reachable subset when nodes are unavailable |  |
| `--wait` | wait for the drain to reach a terminal state |  |
| `--timeout <DURATION>` | maximum time to wait with --wait |  |

#### realtime drain status

Show or wait for a durable realtime drain

`gregale realtime drain status [--wait] [--timeout <DURATION>] <app> <endpoint-id> <operation-id>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | wait for the drain to reach a terminal state |  |
| `--timeout <DURATION>` | maximum time to wait with --wait |  |

### realtime list

List managed realtime endpoints

`gregale realtime list [<app>]`

### realtime get

Show one endpoint and safe auth-rotation status

`gregale realtime get <app> <endpoint-id>`

### realtime create

Create a managed realtime endpoint

`gregale realtime create --callback-url <URL> [--callback-auth-token-stdin] [--callback-auth-token <TOKEN>] [--connect-path <PATH>] [--message-path <PATH>] [--disconnect-path <PATH>] [--auth-mode <MODE>] [--auth-token-stdin] [--auth-token <TOKEN>] [--auth-issuer <URL>] [--auth-jwks-url <URL>] [--auth-audience <AUDIENCE>]... [--auth-algorithm <ALG>]... [--auth-claim <KEY=VALUE>]... [--allowed-origin <ORIGIN>]... [--max-connections <N>] [--max-message-bytes <N>] [--max-connection-age-seconds <SECONDS>] [--enabled[=true|false]] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--callback-url <URL>` | application callback URL | required |
| `--callback-auth-token-stdin` | read the callback bearer token from stdin (this or --callback-auth-token is required) |  |
| `--callback-auth-token <TOKEN>` | callback bearer token your app verifies (prefer --callback-auth-token-stdin) |  |
| `--connect-path <PATH>` | callback path for connect events |  |
| `--message-path <PATH>` | callback path for message events |  |
| `--disconnect-path <PATH>` | callback path for disconnect events |  |
| `--auth-mode <MODE>` | client auth mode | one of `none` · `static_bearer` · `oidc_jwt` |
| `--auth-token-stdin` | read the client static bearer token from stdin |  |
| `--auth-token <TOKEN>` | client static bearer token (prefer --auth-token-stdin) |  |
| `--auth-issuer <URL>` | OIDC issuer URL |  |
| `--auth-jwks-url <URL>` | OIDC JWKS URL |  |
| `--auth-audience <AUDIENCE>` | OIDC audience (repeatable) |  |
| `--auth-algorithm <ALG>` | OIDC signing algorithm, required for oidc_jwt (repeatable) |  |
| `--auth-claim <KEY=VALUE>` | required OIDC claim as KEY=VALUE (repeatable) |  |
| `--allowed-origin <ORIGIN>` | exact browser origin (repeatable) |  |
| `--max-connections <N>` | per-endpoint connection cap (0 inherits the default) |  |
| `--max-message-bytes <N>` | decoded message size cap (0 inherits the default) |  |
| `--max-connection-age-seconds <SECONDS>` | connection age cap (0 inherits the default) |  |
| `--enabled[=true|false]` | create enabled or disabled | one of `true` · `false` |

### realtime update

Update endpoint callback, auth, or connection policy

`gregale realtime update [--callback-url <URL>] [--callback-auth-token-stdin] [--callback-auth-token <TOKEN>] [--connect-path <PATH>] [--message-path <PATH>] [--disconnect-path <PATH>] [--auth-token-stdin] [--auth-token <TOKEN>] [--auth-mode <MODE>] [--auth-issuer <URL>] [--auth-jwks-url <URL>] [--auth-audience <AUDIENCE>]... [--auth-algorithm <ALG>]... [--auth-claim <KEY=VALUE>]... [--clear-auth-claims] [--allowed-origin <ORIGIN>]... [--clear-allowed-origins] [--max-connections <N>] [--max-message-bytes <N>] [--max-connection-age-seconds <SECONDS>] [--enable] [--disable] [--enabled[=true|false]] <app> <endpoint-id>`

| Flag | Meaning | |
|---|---|---|
| `--callback-url <URL>` | new application callback URL |  |
| `--callback-auth-token-stdin` | read replacement callback bearer token from stdin |  |
| `--callback-auth-token <TOKEN>` | replacement callback bearer token (prefer --callback-auth-token-stdin) |  |
| `--connect-path <PATH>` | new callback path for connect events |  |
| `--message-path <PATH>` | new callback path for message events |  |
| `--disconnect-path <PATH>` | new callback path for disconnect events |  |
| `--auth-token-stdin` | read replacement client bearer token from stdin |  |
| `--auth-token <TOKEN>` | new client static bearer token (prefer --auth-token-stdin) |  |
| `--auth-mode <MODE>` | new client auth mode | one of `none` · `static_bearer` · `oidc_jwt` |
| `--auth-issuer <URL>` | new OIDC issuer URL |  |
| `--auth-jwks-url <URL>` | new OIDC JWKS URL |  |
| `--auth-audience <AUDIENCE>` | replace OIDC audiences (repeatable) |  |
| `--auth-algorithm <ALG>` | replace OIDC signing algorithms (repeatable) |  |
| `--auth-claim <KEY=VALUE>` | set required OIDC claim as KEY=VALUE (repeatable) |  |
| `--clear-auth-claims` | remove all required OIDC claims |  |
| `--allowed-origin <ORIGIN>` | replace exact browser origins (repeatable) |  |
| `--clear-allowed-origins` | remove the browser-origin allowlist |  |
| `--max-connections <N>` | new per-endpoint connection cap |  |
| `--max-message-bytes <N>` | new decoded message size cap |  |
| `--max-connection-age-seconds <SECONDS>` | new connection age cap |  |
| `--enable` | enable the endpoint |  |
| `--disable` | disable the endpoint |  |
| `--enabled[=true|false]` | --enabled or --enabled=false, as on create | one of `true` · `false` |

### realtime delete

Delete a managed realtime endpoint

`gregale realtime delete <app> <endpoint-id> --yes`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm the deletion | required |

### realtime connections

List live connections for an endpoint

`gregale realtime connections [--channel <CHANNEL>] [--principal <PRINCIPAL>] [--limit <N>] [--cursor <TOKEN>] <app> <endpoint-id>`

| Flag | Meaning | |
|---|---|---|
| `--channel <CHANNEL>` | only connections subscribed to this channel |  |
| `--principal <PRINCIPAL>` | only connections for this authenticated principal |  |
| `--limit <N>` | maximum connections to return (1-1000) |  |
| `--cursor <TOKEN>` | continue from a previous response&#39;s next_cursor |  |

### realtime send

Send a message to one live connection

`gregale realtime send [--data <DATA>] [--data-stdin] [--binary] [--principal <PRINCIPAL>] <app> <endpoint-id> <connection-id>`

| Flag | Meaning | |
|---|---|---|
| `--data <DATA>` | message text (or --data-stdin) |  |
| `--data-stdin` | read the message from stdin |  |
| `--binary` | send as a binary frame |  |
| `--principal <PRINCIPAL>` | send to every connection of one principal (with it, 11 more flags: see gregale realtime send --principal &lt;PRINCIPAL&gt; --help) |  |

### realtime receipt

Show client acknowledgements for one sent message

`gregale realtime receipt <app> <endpoint-id> <message-id>`

### realtime close

Close one live connection

`gregale realtime close [--reason <TEXT>] <app> <endpoint-id> <connection-id>`

| Flag | Meaning | |
|---|---|---|
| `--reason <TEXT>` | close reason |  |

### realtime subscribe

Subscribe one live connection to a channel

`gregale realtime subscribe <app> <endpoint-id> <connection-id> <channel>`

### realtime unsubscribe

Remove one live connection from a channel

`gregale realtime unsubscribe <app> <endpoint-id> <connection-id> <channel>`

### realtime publish

Publish a message to a channel

`gregale realtime publish [--data <DATA>] [--data-stdin] [--binary] [--delivery <MODE>] [--idempotency-key <KEY>] <app> <endpoint-id> <channel>`

| Flag | Meaning | |
|---|---|---|
| `--data <DATA>` | message text (or --data-stdin) |  |
| `--data-stdin` | read the message from stdin |  |
| `--binary` | send as a binary frame |  |
| `--delivery <MODE>` | live (the default) | one of `live` |
| `--idempotency-key <KEY>` | stable retry key |  |

### realtime auth

Rotate, finalize, or inspect static bearer auth

#### realtime auth rotate

Stage a new bearer token; the old one stays valid for the grace period

`gregale realtime auth rotate [--token-stdin] [--token <TOKEN>] [--grace-period <SECONDS>] <app> <endpoint-id>`

| Flag | Meaning | |
|---|---|---|
| `--token-stdin` | read the new token from stdin |  |
| `--token <TOKEN>` | new token (prefer --token-stdin) |  |
| `--grace-period <SECONDS>` | seconds the previous token stays valid |  |

#### realtime auth finalize

Retire the previous bearer token now

`gregale realtime auth finalize <app> <endpoint-id>`

#### realtime auth status

Show bearer token rotation state

`gregale realtime auth status <app> <endpoint-id>`


## cron

Schedule requests and commands

`gregale cron [<subcommand>]`

### cron run

Fire one cron immediately or choose and follow a manual request

`gregale cron run [get] [--interactive] [--wait] [--app <SLUG>] [--timeout <DURATION>] [<cron-id>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a task, review and confirm one manual run, then follow its request |  |
| `--wait` | follow the run; exit 0 only if it succeeds (1 failed or cancelled, 3 timeout) |  |
| `--app <SLUG>` | app slug for interactive selection (linked app or picker by default) |  |
| `--timeout <DURATION>` | maximum follow duration with --wait or --interactive (default 2m) |  |

Examples:

```sh
gregale cron run --app my-api --interactive
gregale cron run <cron-id>
gregale cron run <cron-id> --wait
```

#### cron run get

Read or follow an existing manual fire request

`gregale cron run get [--wait] [--timeout <DURATION>] <request-id>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | follow the existing request until terminal status |  |
| `--timeout <DURATION>` | maximum wait duration (default 2m; requires --wait) |  |

Examples:

```sh
gregale cron run get REQUEST_ID --wait --timeout 5m
```

### cron list

List cron rules

`gregale cron list [--app <slug>] [--selector|-l <SELECTOR>] [--one-off]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked app; optional with -l) |  |
| `--selector|-l <SELECTOR>` | only crons whose labels match (preview) |  |
| `--one-off` | list one-off requests (--at or --in) instead of cron rules |  |

### cron create

Schedule a POST to an app path, or a deployment command

`gregale cron create [--at <RFC3339>] [--in <DURATION>] [--interactive] [--app <slug>] [--schedule <EXPR>] [--path <PATH>] [--command <EXEC>] [--arg <ARG>] [--shell] [--timeout-seconds <N>] [--max-output-bytes <N>] [--timezone <TZ>] [--skip-if-running] [--retry-max <N>] [--retry-backoff-seconds <N>] [--schedule-policy <JSON>] [--failure-rules <JSON>]`

| Flag | Meaning | |
|---|---|---|
| `--at <RFC3339>` | send one request at this RFC3339 time instead of on a schedule |  |
| `--in <DURATION>` | send one request after this delay (such as 30m) instead of on a schedule |  |
| `--interactive` | choose an HTTP path, schedule, and timezone, preview run times, and confirm creation |  |
| `--app <slug>` | app slug (defaults to linked context; interactive mode can also pick one) |  |
| `--schedule <EXPR>` | five-field cron expression (required unless interactive) |  |
| `--path <PATH>` | path the cron sends a POST to (mutually exclusive with --command) |  |
| `--command <EXEC>` | executable for a deployment command cron (preview: needs app tasks) |  |
| `--arg <ARG>` | append one command argument (repeatable) |  |
| `--shell` | run --command as one shell string |  |
| `--timeout-seconds <N>` | command timeout (default 600 seconds) |  |
| `--max-output-bytes <N>` | captured output limit (default 1048576 bytes) |  |
| `--timezone <TZ>` | IANA timezone (default UTC) |  |
| `--skip-if-running` | skip fires while the previous run is active |  |
| `--retry-max <N>` | additional command attempts after failure or timeout |  |
| `--retry-backoff-seconds <N>` | base retry delay; doubles per attempt |  |
| `--schedule-policy <JSON>` | versioned schedule policy JSON |  |
| `--failure-rules <JSON>` | versioned failure and outcome-code rules JSON |  |

Examples:

```sh
gregale cron create --app my-api --interactive
gregale cron create --app my-api --at 2030-01-01T09:00:00Z --path /report
gregale cron create --app my-api --in 30m --path /reminders
```

With --at or --in, add schedules one request instead of a recurring cron and takes the flags of `gregale delayed-task add` (--payload, --method, --header, retries); --schedule and the command flags belong to recurring crons.

### cron get

Show one cron rule

`gregale cron get [--one-off] [--app <SLUG>] [--next] <id>`

| Flag | Meaning | |
|---|---|---|
| `--one-off` | show a one-off request (--at or --in) instead of a cron rule |  |
| `--app <SLUG>` | with --one-off, require the request to belong to this app |  |
| `--next` | show upcoming expression times across app tasks |  |

### cron update

Update one cron rule

`gregale cron update [--interactive] [--app <SLUG>] [--schedule <EXPR>] [--path <PATH>] [--timezone <TZ>] [--enable] [--disable] [--skip-if-running] [--allow-overlap] [--retry-max <N>] [--retry-backoff-seconds <N>] [--schedule-policy <JSON>] [--failure-rules <JSON>] [--clear-schedule-policy] [--clear-failure-rules] [<id>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose an HTTP task, edit current values, preview times, and confirm changes |  |
| `--app <SLUG>` | app slug for interactive task selection (linked app or picker by default) |  |
| `--schedule <EXPR>` | new five-field cron expression |  |
| `--path <PATH>` | path the cron sends a POST to |  |
| `--timezone <TZ>` | IANA timezone |  |
| `--enable` | enable the cron |  |
| `--disable` | disable the cron |  |
| `--skip-if-running` | skip fires while a previous run is active |  |
| `--allow-overlap` | allow scheduled fires to overlap |  |
| `--retry-max <N>` | additional command attempts after failure or timeout |  |
| `--retry-backoff-seconds <N>` | base retry delay; doubles per attempt |  |
| `--schedule-policy <JSON>` | replace versioned schedule policy JSON |  |
| `--failure-rules <JSON>` | replace versioned failure and outcome-code rules JSON |  |
| `--clear-schedule-policy` | remove the schedule policy |  |
| `--clear-failure-rules` | remove the failure rules |  |

Examples:

```sh
gregale cron update --app my-api --interactive
```

### cron delete

Delete one cron rule

`gregale cron delete [--yes] <id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | accepted for scripts; cron delete does not prompt |  |

### cron runs

Show execution history

`gregale cron runs [--interactive] [--app <SLUG>] [--cursor <CURSOR>] [--limit <N>] [--run <TASK-ID>] [<id>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a task, browse runs, and inspect command output |  |
| `--app <SLUG>` | app slug for interactive selection (linked app or picker by default) |  |
| `--cursor <CURSOR>` | pagination cursor for older runs (also --before) |  |
| `--limit <N>` | max runs to show (1..100) |  |
| `--run <TASK-ID>` | show details and captured output for one command run |  |

Examples:

```sh
gregale cron runs --app my-api --interactive
gregale cron runs <id>
```

### cron occurrences

Inspect scheduled occurrence decisions

`gregale cron occurrences [--before <ID>] [--cursor <ID>] [--all] [--limit <N>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--before <ID>` | alias for --cursor |  |
| `--cursor <ID>` | opaque continuation cursor |  |
| `--all` | walk every page using --limit and --cursor |  |
| `--limit <N>` | max occurrence decisions (1..200) |  |

### cron cancel

Cancel a command-cron run, or a one-off request

`gregale cron cancel [--app <SLUG>] <cron-id> <run-id> | <request-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | with a one-off request, require it to belong to this app |  |

With one id, cancels a one-off request made with --at or --in; --app then requires it to belong to that app.


## job

Manage jobs that run to completion

`gregale job [<subcommand>]`

Examples:

```sh
gregale job
gregale job overview nightly-report
gregale job --help
```

### job artifact

download · get

#### job artifact download

Download and verify current managed artifacts

`gregale job artifact download [--task <N>] [--out <PATH>] [--all] [--all-tasks] [--include <GLOB>] [--exclude <GLOB>] [--dry-run] [--resume] [--out-dir <DIR>] [<name>] [<run-id|latest>] [<task-index>] [<artifact-name>]`

| Flag | Meaning | |
|---|---|---|
| `--task <N>` | single-artifact task index; omitted Job uses local defaults, omitted run uses latest |  |
| `--out <PATH>` | new destination file; required for a single artifact |  |
| `--all` | download all current managed artifacts |  |
| `--all-tasks` | download current managed artifacts across all task pages into task directories |  |
| `--include <GLOB>` | repeatable artifact-name glob for bulk modes; quote patterns |  |
| `--exclude <GLOB>` | repeatable artifact-name glob to omit in bulk modes; exclusions take precedence |  |
| `--dry-run` | preview bulk destinations, bytes, and conflicts; requires --all or --all-tasks |  |
| `--resume` | verify and skip matching files; requires bulk mode and an explicit run UUID |  |
| `--out-dir <DIR>` | destination directory, created when missing; required in bulk mode |  |

Examples:

```sh
gregale job artifact download --task 2 report.csv --out report.csv
gregale job artifact download nightly-report latest 0 report.csv --out report.csv
```

#### job artifact get

Verify a managed result and get a signed URL

`gregale job artifact get [--interactive] [<name>] [<run-id|latest>] [<task-index>] [<artifact-name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a task and managed output artifact |  |

Examples:

```sh
gregale job artifact get nightly-report latest 0 report.csv
gregale job artifact get --interactive
gregale job artifact get <name> <run-id> <task-index> <artifact-name>
```

### job replay

Replay unsuccessful tasks of a Job run

`gregale job replay [--dry-run] [--results] [--include <GLOB>] [--exclude <GLOB>] [--all-artifacts] [--wait] [--wait-timeout <DURATION>] [--poll-interval <DURATION>] [--interactive] [<name>] [<run-id|latest>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | read source tasks and preview replay without starting a new run |  |
| `--results` | wait for recovery success and collect outputs into ./results/JOB/NEW_RUN_ID, verifying existing files |  |
| `--include <GLOB>` | artifact-name glob; requires --results |  |
| `--exclude <GLOB>` | artifact-name glob to omit; requires --results |  |
| `--all-artifacts` | ignore saved artifact filters; requires --results |  |
| `--wait` | wait for the new recovery run |  |
| `--wait-timeout <DURATION>` | wait deadline after replay acceptance (default 10m; requires --wait or --results) |  |
| `--poll-interval <DURATION>` | wait read interval (default 2s; 1s to 1h; requires --wait or --results) |  |
| `--interactive` | choose a source run, review unsuccessful tasks, and confirm replay |  |

Examples:

```sh
gregale job replay nightly-report latest --dry-run
gregale job replay --results
gregale job replay
gregale job replay nightly-report latest --wait
gregale job replay nightly-report RUN_ID --wait
gregale job replay --interactive
```

An omitted Job uses local defaults; an omitted run uses the latest.

### job resume

Recover a saved Job run: observe, read failures or collect results

`gregale job resume [--dry-run] [--run <UUID|PREFIX>] [--list] [--overview] [--current-connection] [--forget <UUID>] [--timeout <DURATION>] [--poll-interval <DURATION>] [--job <NAME>] [--saved-job] [--latest] [--logs] [--results]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview the selected run and action offline; no waiting, API access, or file writes |  |
| `--run <UUID|PREFIX>` | saved run UUID or unique prefix (at least 8 characters), resolved on the current profile/API |  |
| `--list` | list saved identifiers without API access |  |
| `--overview` | group recorded statuses into in progress, finished, and unavailable; retains records |  |
| `--current-connection` | filter --list or --overview by current profile and API; retain all records |  |
| `--forget <UUID>` | remove one local record only; requires its recorded API/profile, makes no requests |  |
| `--timeout <DURATION>` | maximum wait (default 10m) or overview duration (default 30s); positive |  |
| `--poll-interval <DURATION>` | poll interval (default 2s; 1s to 1h) |  |
| `--job <NAME>` | filter saved runs by exact Job name on the current profile/API; supports --list and --overview |  |
| `--saved-job` | use the Job name from local jobs defaults; excludes --job and --forget; inherits no run settings |  |
| `--latest` | select the most recently recorded run for --saved-job on the current profile/API; excludes explicit run and maintenance selectors |  |
| `--logs` | read current failed-task logs from the exact recorded run; accepts --job and --run |  |
| `--results` | wait for success and collect exact recorded run outputs into ./results/JOB/RUN_ID |  |

Examples:

```sh
gregale job resume --list
gregale job resume --job nightly-report --overview
gregale job resume --job nightly-report --logs
gregale job resume --job nightly-report --results
gregale job resume --run RUN_ID
```

### job list

List jobs in this account

`gregale job list [--limit <N>] [--offset <N>] [--all] [--selector|-l <SELECTOR>]`

| Flag | Meaning | |
|---|---|---|
| `--limit <N>` | page size (1..200, default 50) |  |
| `--offset <N>` | starting offset (&gt;= 0) |  |
| `--all` | walk every page using --limit and --offset |  |
| `--selector|-l <SELECTOR>` | only jobs whose labels match (preview) |  |

### job create

Create a new job

`gregale job create [--interactive] [--image <REF>] [--command <ARGV>] [--ram <MB>] [--timeout <SECONDS>] [--parallelism <N>] [--retries <N>] [--schedule <EXPR>] [--timezone <TZ>] [--schedule-policy <JSON>] [--failure-rules <JSON>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a name, image, command, resources, and optional recurring schedule |  |
| `--image <REF>` | OCI image (required unless interactive) |  |
| `--command <ARGV>` | comma-separated entrypoint (e.g. /bin/sh,-c,echo hi); escape a comma inside an argument with a backslash, pass a JSON array, or give the command after -- |  |
| `--ram <MB>` | billable memory in MB (0 = plan default) |  |
| `--timeout <SECONDS>` | per-task wall-clock deadline (0 = plan default) |  |
| `--parallelism <N>` | max concurrent tasks across a run (0 = plan default) |  |
| `--retries <N>` | per-task max retries (0 = plan default) |  |
| `--schedule <EXPR>` | recurring five-field cron schedule |  |
| `--timezone <TZ>` | IANA timezone for the recurring schedule |  |
| `--schedule-policy <JSON>` | versioned recurring schedule policy JSON |  |
| `--failure-rules <JSON>` | versioned exit-code and outcome retry rules JSON |  |

Examples:

```sh
gregale job create --interactive
```

### job get

Inspect Job readiness (saved Job by default)

`gregale job get [--check] [--wait-ready] [--timeout <DURATION>] [--poll-interval <DURATION>] [--next] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--check` | exit 0 only for an active Job with a ready image; excludes --wait-ready |  |
| `--wait-ready` | wait for selected image preparation |  |
| `--timeout <DURATION>` | maximum image wait (default 5m) |  |
| `--poll-interval <DURATION>` | polling interval (default 2s) |  |
| `--next` | show upcoming recurring Job times and readiness |  |

Examples:

```sh
gregale job get
gregale job get --check
gregale job get --wait-ready
gregale job get my-job --wait-ready --timeout 5m
```

### job update

Update one job

`gregale job update [--interactive] [--image <REF>] [--command <ARGV>] [--ram <MB>] [--timeout <SECONDS>] [--parallelism <N>] [--retries <N>] [--pause] [--resume] [--schedule <EXPR>] [--timezone <TZ>] [--unschedule] [--schedule-policy <JSON>] [--failure-rules <JSON>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a Job, edit resources and schedule, and confirm changes |  |
| `--image <REF>` | new OCI image |  |
| `--command <ARGV>` | new comma-separated entrypoint (e.g. /bin/sh,-c,echo hi); escape a comma inside an argument with a backslash, pass a JSON array, or give the command after -- |  |
| `--ram <MB>` | new RAM (MB) |  |
| `--timeout <SECONDS>` | new per-task timeout |  |
| `--parallelism <N>` | new max parallel tasks |  |
| `--retries <N>` | new per-task max retries |  |
| `--pause` | halt future dispatches (status=paused) |  |
| `--resume` | resume dispatches (status=active) |  |
| `--schedule <EXPR>` | replace recurring cron schedule |  |
| `--timezone <TZ>` | replace schedule IANA timezone |  |
| `--unschedule` | remove recurring schedule |  |
| `--schedule-policy <JSON>` | replace versioned recurring schedule policy JSON |  |
| `--failure-rules <JSON>` | replace versioned exit-code and outcome retry rules JSON |  |

Examples:

```sh
gregale job update --interactive
```

### job delete

Soft-delete one job

`gregale job delete [--interactive] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a Job, review configuration, and confirm removal |  |

Examples:

```sh
gregale job delete --interactive
```

### job run

Dispatch a new run (fan-out N tasks)

`gregale job run [--saved-job] [--wait-ready] [--image-wait-timeout <DURATION>] [--image-poll-interval <DURATION>] [--interactive] [--wait] [--results] [--out-dir <DIR>] [--all-artifacts] [--include <GLOB>] [--exclude <GLOB>] [--wait-timeout <DURATION>] [--poll-interval <DURATION>] [--dry-run] [--tasks <N>] [--retries <N>] [--timeout <SECONDS>] [--input <ID=REF>] [--input-manifest-uri <URI>] [--input-manifest-sha256 <DIGEST>] [--parallelism <N>] [--flexible] [--eligible-at <RFC3339>] [--latest-start-at <RFC3339>] [--fail-fast] [--failure-rules <JSON>] [<job-name>]`

| Flag | Meaning | |
|---|---|---|
| `--saved-job` | use local jobs defaults for the Job name and omitted settings; excludes a positional Job name |  |
| `--wait-ready` | wait for selected image preparation before submitting |  |
| `--image-wait-timeout <DURATION>` | image preparation deadline (default 5m; requires --wait-ready) |  |
| `--image-poll-interval <DURATION>` | image polling interval (default 2s; requires --wait-ready) |  |
| `--interactive` | choose a Job, review settings, and confirm one run |  |
| `--wait` | wait for the accepted run to succeed (explicit Job only) |  |
| `--results` | wait and collect outputs (default ./results/JOB/RUN_ID) |  |
| `--out-dir <DIR>` | collect whole-run managed artifacts after success; implies --wait |  |
| `--all-artifacts` | ignore saved artifact filters for this invocation |  |
| `--include <GLOB>` | repeatable artifact-name glob for collection; requires --out-dir or --results; quote patterns |  |
| `--exclude <GLOB>` | repeatable artifact-name glob to omit; requires --out-dir or --results; exclusions take precedence |  |
| `--wait-timeout <DURATION>` | wait deadline after acceptance (default 10m; requires --wait, --out-dir, or --results) |  |
| `--poll-interval <DURATION>` | wait read interval (default 2s; 1s to 1h; requires --wait, --out-dir, or --results) |  |
| `--dry-run` | preview effective run settings locally without submitting |  |
| `--tasks <N>` | number of tasks to fan out (or use --input) |  |
| `--retries <N>` | override retry max for this run |  |
| `--timeout <SECONDS>` | override task timeout for this run |  |
| `--input <ID=REF>` | repeatable input binding |  |
| `--input-manifest-uri <URI>` | account-readable input manifest object |  |
| `--input-manifest-sha256 <DIGEST>` | SHA-256 of exact manifest bytes |  |
| `--parallelism <N>` | maximum concurrent tasks |  |
| `--flexible` | use spare capacity within a start window |  |
| `--eligible-at <RFC3339>` | earliest task start |  |
| `--latest-start-at <RFC3339>` | latest task start |  |
| `--fail-fast` | cancel unstarted tasks after permanent failure |  |
| `--failure-rules <JSON>` | override versioned exit-code and outcome retry rules for this run |  |

Examples:

```sh
gregale job run --interactive
gregale job run <job-name>
gregale job run nightly-report --tasks 10 --wait --wait-timeout 10m
gregale job run nightly-report --tasks 10 --out-dir ./results
gregale job run nightly-report --tasks 10 --results
gregale job run --dry-run
gregale job run --saved-job --dry-run
gregale job run --wait-ready --results
```

### job runs

List runs (saved Job by default)

`gregale job runs [--failed-only] [--status <STATUS>] [--limit <N>] [--offset <N>] [--all] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--failed-only` | show failed and dead-letter runs in fetched history; use --all for subsequent pages |  |
| `--status <STATUS>` | filter fetched history by aggregate status; use --all to scan subsequent pages | one of `queued` · `running` · `succeeded` · `failed` · `cancelled` · `dead_letter` |
| `--limit <N>` | page size (1..200, default 50) |  |
| `--offset <N>` | starting offset (&gt;= 0) |  |
| `--all` | walk every page using --limit and --offset |  |

Examples:

```sh
gregale job runs
gregale job runs --failed-only --all
```

### job overview

Summarize Job readiness, latest run and next commands

`gregale job overview [--check] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--check` | exit 0 only for an active Job, ready image, and succeeded latest run |  |

Examples:

```sh
gregale job overview
gregale job overview --check
gregale job overview nightly-report --json
```

Uses the saved Job by default.

### job status

Read one exact or latest Job run summary

`gregale job status [--check] [--conditions] [<name>] [<run-id|latest>]`

| Flag | Meaning | |
|---|---|---|
| `--check` | exit 0 only when the recorded run status is succeeded |  |
| `--conditions` | print the run&#39;s Succeeded and Progressing conditions instead (preview) |  |

Examples:

```sh
gregale job status
gregale job status nightly-report
gregale job status nightly-report RUN_ID --check
gregale job status nightly-report latest
gregale --json jobs status nightly-report RUN_ID
```

Uses the saved Job and its latest run by default.

### job occurrences

Inspect recurring schedule decisions

`gregale job occurrences [--interactive] [--before <ID>] [--cursor <ID>] [--all] [--limit <N>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a Job and browse scheduled occurrence decisions |  |
| `--before <ID>` | alias for --cursor |  |
| `--cursor <ID>` | opaque continuation cursor |  |
| `--all` | walk every page using --limit and --cursor |  |
| `--limit <N>` | max occurrence decisions (1..200) |  |

Examples:

```sh
gregale job occurrences --interactive
```

### job wait

Follow a Job run (saved Job and latest by default)

`gregale job wait [--for <CONDITION>] [--interactive] [--out-dir <DIR>] [--include <GLOB>] [--exclude <GLOB>] [--timeout <DURATION>] [--poll-interval <DURATION>] [<name>] [<run-id|latest>]`

| Flag | Meaning | |
|---|---|---|
| `--for <CONDITION>` | wait for a run condition instead (Succeeded, Progressing; TYPE=True\|False\|Unknown); exits 0 holds, 1 terminal, 3 timeout, 4 not found (preview) |  |
| `--interactive` | choose a Job and run |  |
| `--out-dir <DIR>` | collect artifacts after success, verifying matching existing files; non-interactive target only |  |
| `--include <GLOB>` | repeatable artifact-name glob for collection; requires --out-dir; quote patterns |  |
| `--exclude <GLOB>` | repeatable artifact-name glob to omit; requires --out-dir; exclusions take precedence |  |
| `--timeout <DURATION>` | maximum wait duration (default 10m) |  |
| `--poll-interval <DURATION>` | polling interval (default 2s) |  |

Examples:

```sh
gregale job wait
gregale job wait nightly-report
gregale job wait nightly-report latest --timeout 10m
gregale job wait --interactive
gregale job wait my-job RUN_ID --timeout 10m --json
```

### job cancel

Cancel a run

`gregale job cancel [--dry-run] [--interactive] [--yes] [<name>] [<run-id>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | inspect target status, task counts, and cancellation effects without cancelling |  |
| `--interactive` | choose an unfinished run, review progress, and confirm cancellation |  |
| `--yes` | accepted for consistency; cancel does not prompt |  |

Examples:

```sh
gregale job cancel nightly-report RUN_ID --dry-run
gregale job cancel --interactive
```

### job defaults

Show or manage non-secret project-local Job defaults

Examples:

```sh
gregale job defaults
gregale job defaults show
gregale job defaults --help
```

#### job defaults set

Replace saved Job defaults

`gregale job defaults set [--dry-run] [--tasks <N>] [--results] [--wait-ready] [--include <GLOB>] [--exclude <GLOB>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview current/proposed settings without saving or submitting |  |
| `--tasks <N>` | default positive task count |  |
| `--results` | collect results by default |  |
| `--wait-ready` | wait for image preparation before submitting by default |  |
| `--include <GLOB>` | repeatable saved artifact-name glob; quote patterns |  |
| `--exclude <GLOB>` | repeatable saved artifact-name glob to omit |  |

#### job defaults update

Change saved Job defaults while preserving omitted settings

`gregale job defaults update [--dry-run] [--tasks <N>] [--clear-tasks] [--results] [--wait-ready] [--include <GLOB>] [--exclude <GLOB>] [--all-artifacts] [--add-include <GLOB>]... [--remove-include <GLOB>]... [--add-exclude <GLOB>]... [--remove-exclude <GLOB>]... [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview changes while preserving omitted settings; no writes or submissions |  |
| `--tasks <N>` | replace default positive task count |  |
| `--clear-tasks` | unset saved task count while preserving other settings; excludes --tasks |  |
| `--results` | replace results preference; use --results=false to disable |  |
| `--wait-ready` | replace image-wait preference; use --wait-ready=false to disable |  |
| `--include <GLOB>` | repeatable glob; explicit filters replace both saved lists |  |
| `--exclude <GLOB>` | repeatable glob to omit; explicit filters replace both saved lists |  |
| `--all-artifacts` | clear saved artifact filters |  |
| `--add-include <GLOB>` | append include glob; preserve other filters and skip duplicates |  |
| `--remove-include <GLOB>` | remove exact saved include glob; unknown patterns fail |  |
| `--add-exclude <GLOB>` | append exclude glob; preserve other filters and skip duplicates |  |
| `--remove-exclude <GLOB>` | remove exact saved exclude glob; unknown patterns fail |  |

Examples:

```sh
gregale job defaults update --tasks 3 --dry-run
gregale job defaults update --clear-tasks --dry-run
gregale job defaults update --results=false
gregale job defaults update --all-artifacts
```

#### job defaults show

Show saved Job settings, their path, and local recovery readiness

`gregale job defaults show`

#### job defaults clear

Remove saved Job defaults

`gregale job defaults clear [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | show settings and inheritance effects without removing the file |  |

Examples:

```sh
gregale job defaults clear --dry-run
```

### job results

Wait for success and collect outputs

`gregale job results [--out-dir <DIR>] [--all-artifacts] [--dry-run] [--timeout <DURATION>] [--poll-interval <DURATION>] [--include <GLOB>] [--exclude <GLOB>] [<name>] [<run-id|latest>]`

| Flag | Meaning | |
|---|---|---|
| `--out-dir <DIR>` | local destination (default ./results/JOB/RUN_ID) |  |
| `--all-artifacts` | ignore saved artifact filters for this invocation |  |
| `--dry-run` | preview current artifacts without waiting or writing files |  |
| `--timeout <DURATION>` | maximum wait duration (default 10m) |  |
| `--poll-interval <DURATION>` | polling interval (default 2s) |  |
| `--include <GLOB>` | repeatable artifact-name glob; quote patterns |  |
| `--exclude <GLOB>` | repeatable artifact-name glob to omit; exclusions take precedence |  |

Examples:

```sh
gregale job results nightly-report
gregale job results nightly-report latest --out-dir ./results
gregale job results nightly-report latest --out-dir ./results --dry-run
```

Output files that already exist are verified, not replaced.

### job tasks

List tasks (saved Job and latest run by default)

`gregale job tasks [--all] [--limit <N>] [--offset <N>] [--unsuccessful-only] [--failed-only] [--artifacts-only] [--include <GLOB>] [--exclude <GLOB>] [--interactive] [<name>] [<run-id|latest>]`

| Flag | Meaning | |
|---|---|---|
| `--all` | read all task pages from the starting offset |  |
| `--limit <N>` | task page size (1..200) |  |
| `--offset <N>` | starting task offset (non-negative) |  |
| `--unsuccessful-only` | scan all task pages for failed, timeout, oom, and cancelled tasks |  |
| `--failed-only` | scan all task pages and show failed, timeout, and oom tasks |  |
| `--artifacts-only` | scan task pages for valid manifests containing artifacts |  |
| `--include <GLOB>` | repeatable artifact-name glob; requires --artifacts-only; quote patterns |  |
| `--exclude <GLOB>` | repeatable artifact-name glob to omit; requires --artifacts-only; exclusions take precedence |  |
| `--interactive` | choose a run, browse task pages, and filter unsuccessful tasks |  |

Examples:

```sh
gregale job tasks --unsuccessful-only
gregale job tasks
gregale job tasks --failed-only
gregale job tasks --artifacts-only
gregale job tasks nightly-report latest --all
gregale job tasks nightly-report latest --failed-only
gregale job tasks nightly-report latest
gregale job tasks --interactive
```

### job attempts

List retained attempts for one task in an exact or latest run

`gregale job attempts [--task <N>] [--unsuccessful-only] [--failed-only] [--all] [--limit <N>] [--offset <N>] [--interactive] [<name>] [<run-id|latest>] [<task-index>]`

| Flag | Meaning | |
|---|---|---|
| `--task <N>` | task index; omitted Job uses local defaults, omitted run uses latest |  |
| `--unsuccessful-only` | filter fetched history to failed, timeout, oom, and cancelled attempts |  |
| `--failed-only` | filter fetched history to failed, timeout, and oom attempts |  |
| `--all` | read all retained attempt pages from the starting offset |  |
| `--limit <N>` | history page size (1..200; server default 50) |  |
| `--offset <N>` | starting history offset (non-negative) |  |
| `--interactive` | choose a task and inspect retained attempts and output |  |

Examples:

```sh
gregale job attempts --task 2 --unsuccessful-only --all
gregale job attempts --task 2 --failed-only --all
gregale job attempts nightly-report latest 0 --all --failed-only
gregale job attempts nightly-report latest 0 --all
gregale job attempts nightly-report latest 0
gregale job attempts --interactive
```

### job retry

Retry one failed task

`gregale job retry [--dry-run] [--results] [--include <GLOB>] [--exclude <GLOB>] [--all-artifacts] [--task <N>] [--wait] [--wait-timeout <DURATION>] [--poll-interval <DURATION>] [--interactive] [<name>] [<run-id>] [<task-index>]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | read task state and preview retry without starting another attempt |  |
| `--results` | wait for success and collect outputs into ./results/JOB/RUN_ID, verifying existing files |  |
| `--include <GLOB>` | artifact-name glob; requires --results |  |
| `--exclude <GLOB>` | artifact-name glob to omit; requires --results |  |
| `--all-artifacts` | ignore saved artifact filters; requires --results |  |
| `--task <N>` | task index; omitted Job uses local defaults, omitted run uses latest |  |
| `--wait` | wait for the whole run after one task retry |  |
| `--wait-timeout <DURATION>` | wait deadline after retry acceptance (default 10m; requires --wait or --results) |  |
| `--poll-interval <DURATION>` | wait read interval (default 2s; 1s to 1h; requires --wait or --results) |  |
| `--interactive` | choose a failed task, review eligibility, and confirm one retry |  |

Examples:

```sh
gregale job retry --task 2 --dry-run
gregale job retry --task 2 --results
gregale job retry --task 2
gregale job retry nightly-report latest --task 2 --wait
gregale job retry nightly-report RUN_ID 0 --wait
gregale job retry --interactive
```

With --task, uses the saved Job and its newest run.

### job artifacts

List recorded task artifacts and managed download commands

`gregale job artifacts [--task <N>] [--attempt <N>] [--include <GLOB>] [--exclude <GLOB>] [<name>] [<run-id|latest>] [<task-index>]`

| Flag | Meaning | |
|---|---|---|
| `--task <N>` | task index; omitted Job uses local defaults, omitted run uses latest |  |
| `--attempt <N>` | retained attempt number (metadata only) |  |
| `--include <GLOB>` | repeatable artifact-name glob; quote patterns |  |
| `--exclude <GLOB>` | repeatable artifact-name glob to omit; exclusions take precedence |  |

Examples:

```sh
gregale job artifacts --task 2
gregale job artifacts --task 2 --attempt 1
gregale job artifacts nightly-report latest 0
```

### job logs

Read unsuccessful-task logs by default, or select one task

`gregale job logs [--follow] [--failed-only] [--unsuccessful-only] [--task <N>] [--attempt <N>] [--interactive] [--max-bytes <N>] [<name>] [<run-id|latest>] [<task-index>]`

| Flag | Meaning | |
|---|---|---|
| `--follow` | stream the task&#39;s output live until it finishes (-f) |  |
| `--failed-only` | scan task pages and read current logs for failed, timeout, and oom tasks |  |
| `--unsuccessful-only` | scan task pages and read current logs for failed, timeout, oom, and cancelled tasks |  |
| `--task <N>` | task index shortcut; omitted Job uses saved defaults, omitted run uses latest |  |
| `--attempt <N>` | read retained output for a positive attempt number (explicit task only) |  |
| `--interactive` | choose a Job, run, and task to inspect |  |
| `--max-bytes <N>` | maximum log payload size (1..1048576) |  |

Examples:

```sh
gregale job logs
gregale job logs nightly-report latest 0 --follow
gregale job logs nightly-report
gregale job logs --failed-only
gregale job logs --task 0
gregale job logs nightly-report --task 0
gregale job logs nightly-report latest 0
gregale job logs --interactive
```

### job registry

Manage private registry credentials for one job

#### job registry list

List registry credentials for the job

`gregale job registry list <job>`

#### job registry set

Store a registry credential for the job

`gregale job registry set [--interactive] --registry <HOST> --user <USER> [--password-stdin] [--password <PASSWORD>] [<job>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a Job, enter a hidden token, and review add or replace |  |
| `--registry <HOST>` | registry host | required |
| `--user <USER>` | registry user | required |
| `--password-stdin` | read the password from stdin |  |
| `--password <PASSWORD>` | registry password (prefer --password-stdin) |  |

Examples:

```sh
gregale job registry set --interactive
```

#### job registry rm

Remove a registry credential from the job

`gregale job registry rm [--interactive] [--registry <HOST>] [<job>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a credential, review metadata, and confirm removal |  |
| `--registry <HOST>` | registry host (required unless interactive) |  |

Examples:

```sh
gregale job registry rm --interactive
```


## workflow

Manage durable workflows

`gregale workflow [<subcommand>]`

### workflow stored

Build, monitor and control stored workflows

Examples:

```sh
gregale workflow stored init --list
gregale workflow stored check --app billing --scenarios scenarios.yaml
gregale workflow stored diff --app billing --name approval-flow
gregale workflow stored init --template scheduled-report --path reports
gregale workflow stored runs --app billing --name approval-flow --status failed
gregale workflow stored diagnose --app billing --name approval-flow --run RUN_ID
gregale workflow stored recovery-preview --app billing --name approval-flow --since 2026-10-01T00:00:00Z --until 2026-10-02T00:00:00Z
gregale workflow stored recover --app billing --name approval-flow --run RUN_ID:COUNT --idempotency-key recovery-batch-1
gregale workflow stored list --app billing
gregale workflow stored get --app billing --name paid-invoice
gregale workflow stored health --app billing --name paid-invoice
gregale workflow stored pause --app billing --name paid-invoice --expected-version VERSION
gregale workflow stored resume --app billing --name paid-invoice --expected-version VERSION
gregale workflow stored revisions list --app billing --name paid-invoice
gregale workflow stored revisions show --app billing --name paid-invoice --revision 42
gregale workflow stored validate --app billing --file stored_workflow.yaml
gregale workflow stored simulate --app billing --file stored_workflow.yaml --input-file sample.json
gregale workflow stored apply --app billing --file stored_workflow.yaml --expected-version 0
gregale workflow stored publish --app billing --name paid-invoice --expected-version VERSION
gregale workflow stored restore --app billing --name paid-invoice --revision 42 --expected-version VERSION
gregale workflow stored delete --app billing --name paid-invoice --expected-version VERSION --yes
```

VERSION is the &#34;version&#34; returned by the previous write (or shown by get/list). Versions come from one counter shared by every stored workflow in the app, so a new draft saved with --expected-version 0 usually returns a version greater than 1.

Revision numbers in `revisions list` (&#34;revision&#34;, also &#34;version&#34;) are what --revision takes. Resume restores the published trigger.enabled; it does not enable a definition with trigger.enabled: false.

#### workflow stored recovery

health · suppress · create · cancel · run · evidence

`gregale workflow stored recovery <health|suppress|create|cancel|run|evidence>`

##### workflow stored recovery health

Inspect recovery execution attention and explicit action hints

`gregale workflow stored recovery health --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |

##### workflow stored recovery suppress

Stop one queued automatic retry

`gregale workflow stored recovery suppress --app <SLUG> --review <UUID> --action <UUID> --policy-version <N> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--review <UUID>` | review ID | required |
| `--action <UUID>` | queued action ID | required |
| `--policy-version <N>` | observed policy version | required |
| `--reason <TEXT>` | why the retry is stopped | required |

##### workflow stored recovery create

Submit a reviewed stored workflow run plan as a durable server job

`gregale workflow stored recovery create --plan <PATH> [--rate <N>] [--execution-deadline <DURATION>] [--execution-stall <DURATION>] [--reason <TEXT>] [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | reviewed run plan | required |
| `--rate <N>` | maximum recoveries per second (1..100) |  |
| `--execution-deadline <DURATION>` | advisory execution deadline (zero disables) |  |
| `--execution-stall <DURATION>` | no-progress warning threshold (default 15m) |  |
| `--reason <TEXT>` | optional operator reason |  |
| `--dry-run` | with --job: review recovery failures and save an explicit retry plan (with it: --app, --position, --plan-out, --key) |  |

##### workflow stored recovery cancel

Review or cancel one admitted recovery generation

`gregale workflow stored recovery cancel --app <SLUG> --job <UUID> --position <N> --resume-count <N> --reason <TEXT> --yes [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--job <UUID>` | native recovery job | required |
| `--position <N>` | frozen item position | required |
| `--resume-count <N>` | reviewed admitted generation | required |
| `--reason <TEXT>` | operator reason | required |
| `--yes` | confirm exact generation cancellation | required |
| `--dry-run` | show the recovery generation it would cancel |  |

##### workflow stored recovery run

Execute a saved recovery plan with a durable per-attempt journal

`gregale workflow stored recovery run --plan <PATH> --journal <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | reviewed recovery plan file | required |
| `--journal <PATH>` | new journal file for this execution | required |

##### workflow stored recovery evidence

Diagnose or repair verified automatic retry evidence

`gregale workflow stored recovery evidence --app <SLUG> --review <UUID> --action <UUID> [--parent] [--repair] [--request-id <UUID>] [--reason <TEXT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--review <UUID>` | automatic retry review | required |
| `--action <UUID>` | automatic retry action | required |
| `--parent` | inspect or repair pending retry parent evidence |  |
| `--repair` | save a verified terminal outcome |  |
| `--request-id <UUID>` | stable repair request identifier |  |
| `--reason <TEXT>` | operator repair reason |  |

#### workflow stored failure

list · policy · resume

`gregale workflow stored failure <list|policy|resume>`

##### workflow stored failure list

List captured initial workflow failures

`gregale workflow stored failure list --app <SLUG> [--name <NAME>] [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | workflow filter |  |
| `--cursor <CURSOR>` | next page cursor (also --after) |  |
| `--limit <N>` | page size (at most 100) |  |

##### workflow stored failure policy

Inspect failure pauses and history, or configure monitoring

`gregale workflow stored failure policy --app <SLUG> --name <NAME> [--enabled <BOOL>] [--expected-version <N>] [--failure-threshold <N>] [--min-completed-runs <N>] [--window-seconds <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--enabled <BOOL>` | enable or disable monitoring; required when configuring |  |
| `--expected-version <N>` | current failure policy version; required when configuring |  |
| `--failure-threshold <N>` | terminal failures needed to pause (1..10000, default 3) |  |
| `--min-completed-runs <N>` | minimum completed outcomes (1..10000, default 5) |  |
| `--window-seconds <N>` | observation window (60..86400, default 300) |  |

Also previews a resume.

##### workflow stored failure resume

Preview retained work and explicitly clear a failure pause

`gregale workflow stored failure resume --app <SLUG> --name <NAME> --expected-generation <N> [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--expected-generation <N>` | current failure pause generation | required |
| `--dry-run` | preview the failure and save a reviewed first recovery plan (with it: --failure, --policy, --plan-out, --key) |  |

#### workflow stored policy

Inspect or set required server publishing checks

`gregale workflow stored policy <publish>`

##### workflow stored policy publish

Inspect or set required server publishing checks

`gregale workflow stored policy publish --app <SLUG> [--mode <MODE>] [--expected-version <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--mode <MODE>` | set publishing requirement (admin scope) | one of `optional` · `scenarios` · `coverage` |
| `--expected-version <N>` | current policy version (required when setting mode) |  |

#### workflow stored event

Execute a reviewed event plan with fresh receipt checks and a journal

`gregale workflow stored event <recover>`

##### workflow stored event recover

Execute a reviewed event plan with fresh receipt checks and a journal

`gregale workflow stored event recover --plan <PATH> --journal <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | reviewed event plan | required |
| `--journal <PATH>` | new execution journal | required |

#### workflow stored event-recovery

Submit a reviewed stored workflow event plan as a durable server job

`gregale workflow stored event-recovery <start>`

##### workflow stored event-recovery start

Submit a reviewed stored workflow event plan as a durable server job

`gregale workflow stored event-recovery start --plan <PATH> [--rate <N>] [--reason <TEXT>] [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | reviewed event plan | required |
| `--rate <N>` | maximum recoveries per second (1..100) |  |
| `--reason <TEXT>` | optional operator reason |  |
| `--dry-run` | save the selected routing actions for review (with it: --app, --name, --source, --event, --idempotency-key, --out) |  |

#### workflow stored failure-recovery

review · evidence · list

`gregale workflow stored failure-recovery <review|evidence|list>`

##### workflow stored failure-recovery review

Prepare, inspect, submit or cancel a durable first recovery review

`gregale workflow stored failure-recovery review --app <SLUG> [--failure <UUID>] [--expected-policy-version <N>] [--review <UUID>] [--decision <DECISION>] [--reason <TEXT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--failure <UUID>` | captured initial failure |  |
| `--expected-policy-version <N>` | saved policy version |  |
| `--review <UUID>` | durable review |  |
| `--decision <DECISION>` | submit or cancel |  |
| `--reason <TEXT>` | operator reason |  |

##### workflow stored failure-recovery evidence

Diagnose or repair verified initial recovery evidence

`gregale workflow stored failure-recovery evidence --app <SLUG> --review <UUID> [--repair] [--request-id <UUID>] [--reason <TEXT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--review <UUID>` | initial recovery review | required |
| `--repair` | save a verified terminal outcome |  |
| `--request-id <UUID>` | stable repair request identifier |  |
| `--reason <TEXT>` | operator repair reason |  |

##### workflow stored failure-recovery list

List retained durable first recovery reviews

`gregale workflow stored failure-recovery list --app <SLUG> [--cursor <UUID>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--cursor <UUID>` | next page cursor (also --after) |  |
| `--limit <N>` | page size |  |

#### workflow stored recovery-policy

Inspect, preview or update recovery policy

`gregale workflow stored recovery-policy <evaluate|history|get|set>`

##### workflow stored recovery-policy evaluate

Compare a proposed recovery policy with recent history

`gregale workflow stored recovery-policy evaluate --app <SLUG> --file <PATH> [--workflow <NAME>] [--since <DURATION>] [--created-after <RFC3339>] [--created-before <RFC3339>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--file <PATH>` | proposed policy JSON with expected_version | required |
| `--workflow <NAME>` | only sample this workflow |  |
| `--since <DURATION>` | lookback, at most 30 days (default 7d) |  |
| `--created-after <RFC3339>` | inclusive start; excludes --since |  |
| `--created-before <RFC3339>` | inclusive end |  |

##### workflow stored recovery-policy history

Inspect policy decisions and export prepared plans

`gregale workflow stored recovery-policy history --app <SLUG> [--review <UUID>] [--plan-out <PATH>] [--cursor <UUID>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--review <UUID>` | retained review |  |
| `--plan-out <PATH>` | export selected prepared plan |  |
| `--cursor <UUID>` | review pagination cursor (also --after) |  |
| `--limit <N>` | page limit |  |

##### workflow stored recovery-policy get

Inspect, preview or update recovery policy

`gregale workflow stored recovery-policy get --app <SLUG> [--file <PATH>] [--preview] [--queue] [--control <pause|resume>] [--reason <TEXT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--file <PATH>` | policy JSON with expected_version |  |
| `--preview` | preview --file without changing policy |  |
| `--queue` | inspect automatic retry queue |  |
| `--control <pause|resume>` | control automatic execution |  |
| `--reason <TEXT>` | operator control reason |  |

##### workflow stored recovery-policy set

Inspect, preview or update recovery policy

`gregale workflow stored recovery-policy set --app <SLUG> [--file <PATH>] [--preview] [--queue] [--control <pause|resume>] [--reason <TEXT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--file <PATH>` | policy JSON with expected_version |  |
| `--preview` | preview --file without changing policy |  |
| `--queue` | inspect automatic retry queue |  |
| `--control <pause|resume>` | control automatic execution |  |
| `--reason <TEXT>` | operator control reason |  |

#### workflow stored recovery-response

apply · status · check

`gregale workflow stored recovery-response <apply|status|check>`

##### workflow stored recovery-response apply

Apply saved actions with durable receipts

`gregale workflow stored recovery-response apply --plan <PATH> --yes [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | saved response plan | required |
| `--yes` | confirm reviewed actions | required |
| `--dry-run` | save the cancellation and retry actions for review (with it, 8 more flags: see gregale workflow stored recovery-response apply --dry-run --help) |  |

##### workflow stored recovery-response status

Reconcile retained action receipts and execution outcomes

`gregale workflow stored recovery-response status --plan <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | saved response plan | required |

##### workflow stored recovery-response check

Recheck saved actions without applying

`gregale workflow stored recovery-response check --plan <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | saved response plan | required |

#### workflow stored live

Start, observe and check saved cases against real execution

`gregale workflow stored live <check|run|list|start|get|wait>`

##### workflow stored live check

Require passing suite evidence for a candidate target

`gregale workflow stored live check --app <SLUG> --name <NAME> [--policy <FILE>] [--baseline <UUID>] [--baseline-name <NAME>] --candidate <UUID> --expected-version <N> --expected-published-version <N> --expected-deployment-id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--policy <FILE>` | versioned required-case coverage policy JSON |  |
| `--baseline <UUID>` | retained baseline suite UUID; exclusive with baseline-name |  |
| `--baseline-name <NAME>` | resolve a named baseline; exclusive with baseline |  |
| `--candidate <UUID>` | distinct retained candidate suite UUID | required |
| `--expected-version <N>` | expected candidate saved stored workflow version | required |
| `--expected-published-version <N>` | expected candidate published revision | required |
| `--expected-deployment-id <UUID>` | expected candidate live default deployment UUID | required |

Read-only.

##### workflow stored live run

Run selected live cases sequentially with resumable private progress

`gregale workflow stored live run [--app <SLUG>] [--name <NAME>] [--case <NAME>] [--expected-version <N>] [--expected-published-version <N>] [--expected-deployment-id <UUID>] [--idempotency-key <KEY>] [--journal <PATH>] [--resume <PATH>] [--share] --confirm-real-actions [--timeout <DURATION>] [--poll-interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for a new suite |  |
| `--name <NAME>` | stored workflow name for a new suite |  |
| `--case <NAME>` | explicit case selection; repeat in execution order, at most 32 |  |
| `--expected-version <N>` | saved stored workflow version for a new suite |  |
| `--expected-published-version <N>` | published revision for a new suite |  |
| `--expected-deployment-id <UUID>` | live default deployment UUID for a new suite |  |
| `--idempotency-key <KEY>` | stable suite key for a new suite |  |
| `--journal <PATH>` | new private progress file; required for a new suite |  |
| `--resume <PATH>` | continue the original selection from this suite journal |  |
| `--share` | save a new suite in shared dashboard history; persisted for resume |  |
| `--confirm-real-actions` | confirm execution of remaining selected cases | required |
| `--timeout <DURATION>` | total invocation deadline (default 5m, up to 1h) |  |
| `--poll-interval <DURATION>` | poll interval (default 3s, 1s to 1m) |  |

##### workflow stored live list

Read current target IDs and recent live verifications

`gregale workflow stored live list --app <SLUG> --name <NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |

##### workflow stored live start

Explicitly start one saved case against real handlers

`gregale workflow stored live start --app <SLUG> --name <NAME> --case <NAME> --expected-version <N> --expected-published-version <N> --expected-deployment-id <UUID> --idempotency-key <KEY> --confirm-real-actions [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--case <NAME>` | saved case with live expectations | required |
| `--expected-version <N>` | current saved stored workflow version | required |
| `--expected-published-version <N>` | published stored workflow revision | required |
| `--expected-deployment-id <UUID>` | live default deployment UUID | required |
| `--idempotency-key <KEY>` | stable key; retry only with the original start flags | required |
| `--confirm-real-actions` | confirm this case can perform real actions | required |
| `--wait` | wait and require a current passing assertion verdict |  |
| `--timeout <DURATION>` | maximum wait (default 5m, up to 1h) |  |
| `--poll-interval <DURATION>` | poll interval (default 3s, 1s to 1m) |  |

##### workflow stored live get

Read one verification without requiring a verdict

`gregale workflow stored live get --app <SLUG> --name <NAME> --run <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--run <UUID>` | existing live verification run UUID | required |

##### workflow stored live wait

Observe a run, check assertions and require a passing verdict

`gregale workflow stored live wait --app <SLUG> --name <NAME> --run <UUID> [--timeout <DURATION>] [--poll-interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--run <UUID>` | existing live verification run UUID | required |
| `--timeout <DURATION>` | maximum wait (default 5m, up to 1h) |  |
| `--poll-interval <DURATION>` | poll interval (default 3s, 1s to 1m) |  |

#### workflow stored baseline

Manage named baselines and inspect audit history

`gregale workflow stored baseline <retire|list|get|history|promote>`

##### workflow stored baseline retire

Permanently retire a baseline with audit history

`gregale workflow stored baseline retire --app <SLUG> --name <NAME> --baseline-name <NAME> --retirement-id <UUID> --expected-revision <N> --confirm-retirement`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--baseline-name <NAME>` | named release track, such as production | required |
| `--retirement-id <UUID>` | stable retirement UUID; preserve for retries | required |
| `--expected-revision <N>` | current positive baseline revision | required |
| `--confirm-retirement` | confirm permanent retirement; release slot and evidence pin | required |

Protected by revision checks.

##### workflow stored baseline list

Find active baselines and read retained evidence health

`gregale workflow stored baseline list --app <SLUG> --name <NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |

Never executes anything.

##### workflow stored baseline get

Read the current immutable promotion receipt

`gregale workflow stored baseline get --app <SLUG> --name <NAME> --baseline-name <NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--baseline-name <NAME>` | named release track, such as production | required |

##### workflow stored baseline history

Read up to 100 recent promotions

`gregale workflow stored baseline history --app <SLUG> --name <NAME> --baseline-name <NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--baseline-name <NAME>` | named release track, such as production | required |

##### workflow stored baseline promote

Promote passing evidence to a baseline with revision checks

`gregale workflow stored baseline promote --app <SLUG> --name <NAME> --baseline-name <NAME> --suite <UUID> --promotion-id <UUID> --expected-revision <N> --expected-version <N> --expected-published-version <N> --expected-deployment-id <UUID> --policy <FILE>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--baseline-name <NAME>` | named release track, such as production | required |
| `--suite <UUID>` | passing retained suite UUID | required |
| `--promotion-id <UUID>` | stable promotion UUID; preserve for retries | required |
| `--expected-revision <N>` | current baseline revision; explicit 0 creates | required |
| `--expected-version <N>` | expected candidate saved version | required |
| `--expected-published-version <N>` | expected published revision | required |
| `--expected-deployment-id <UUID>` | expected candidate deployment UUID | required |
| `--policy <FILE>` | version 2 coverage and age policy JSON | required |

Never executes workflows.

#### workflow stored diff

Compare draft and published definition fields without exposing values

`gregale workflow stored diff --app <SLUG> --name <NAME>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |

#### workflow stored check

Check simulation scenarios and expected step outcomes

`gregale workflow stored check --app <SLUG> --scenarios <PATH> [--require-coverage] [--suggest] [--suggest-out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--scenarios <PATH>` | scenario suite YAML or JSON file | required |
| `--require-coverage` | fail on unexcluded coverage hints |  |
| `--suggest` | write coverage scenario starters to a new file |  |
| `--suggest-out <PATH>` | new suggestion file (requires --suggest; defaults beside the suite) |  |

#### workflow stored init

Create a local stored workflow starter with simulation samples

`gregale workflow stored init [--template <NAME>] [--path <DIR>] [--list]`

| Flag | Meaning | |
|---|---|---|
| `--template <NAME>` | stored workflow starter name |  |
| `--path <DIR>` | new directory (defaults to starter name) |  |
| `--list` | list starters without creating files |  |

#### workflow stored list

List stored workflow versions and ownership for an app

`gregale workflow stored list --app <SLUG> [--env <ENV>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |

#### workflow stored get

Inspect stored workflow state or export a definition

`gregale workflow stored get --app <SLUG> [--env <ENV>] --name <NAME> [--definition-out <PATH>] [--published]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--definition-out <PATH>` | export the selected definition as JSON to a new file |  |
| `--published` | export the published definition instead of the draft |  |

#### workflow stored runs

List run history for one stored workflow

`gregale workflow stored runs --app <SLUG> --name <NAME> [--status <STATUS>] [--limit <N>] [--offset <N>] [--created-after <RFC3339>] [--created-before <RFC3339>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--status <STATUS>` | pending, running, awaiting_event, succeeded, failed or dead |  |
| `--limit <N>` | page size (1..100, default 50) |  |
| `--offset <N>` | page offset |  |
| `--created-after <RFC3339>` | inclusive RFC3339 creation-time start |  |
| `--created-before <RFC3339>` | inclusive RFC3339 creation-time end |  |

#### workflow stored diagnose

Diagnose a run belonging to the selected stored workflow

`gregale workflow stored diagnose --app <SLUG> --name <NAME> --run <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--run <UUID>` | workflow run UUID | required |

#### workflow stored history

Inspect retained recovery automation history

`gregale workflow stored history --app <SLUG> [--workflow <NAME>] [--run <UUID>] [--policy-version <N>] [--created-after <RFC3339>] [--created-before <RFC3339>] [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--workflow <NAME>` | native workflow filter |  |
| `--run <UUID>` | native run filter |  |
| `--policy-version <N>` | policy version filter |  |
| `--created-after <RFC3339>` | inclusive start |  |
| `--created-before <RFC3339>` | inclusive end |  |
| `--cursor <CURSOR>` | next page cursor (also --after) |  |
| `--limit <N>` | page size (default 25, max 100) |  |

#### workflow stored health

Inspect app recovery health or named stored workflow run reliability

`gregale workflow stored health [--stall-after-seconds <SECONDS>] --app <SLUG> [--name <NAME>] [--created-after <RFC3339>] [--created-before <RFC3339>]`

| Flag | Meaning | |
|---|---|---|
| `--stall-after-seconds <SECONDS>` | app recovery evaluation threshold (default 300) |  |
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name |  |
| `--created-after <RFC3339>` | inclusive RFC3339 window start (max 30 days) |  |
| `--created-before <RFC3339>` | inclusive RFC3339 window end |  |

#### workflow stored report

Summarize workflow recovery outcomes over a time window

`gregale workflow stored report --app <SLUG> [--workflow <NAME>] [--policy-version <N>] [--since <DURATION>] [--created-after <RFC3339>] [--created-before <RFC3339>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--workflow <NAME>` | workflow name filter |  |
| `--policy-version <N>` | policy version filter |  |
| `--since <DURATION>` | lookback, at most 30 days (default 7d) |  |
| `--created-after <RFC3339>` | inclusive start; excludes --since |  |
| `--created-before <RFC3339>` | inclusive end |  |

#### workflow stored recover

Resume selected failed runs with per-run generation checks

`gregale workflow stored recover [--plan-out <PATH>] --app <SLUG> --name <NAME> --run <UUID:COUNT> --idempotency-key <KEY>`

| Flag | Meaning | |
|---|---|---|
| `--plan-out <PATH>` | save reviewed selection to a new plan file without resuming |  |
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--run <UUID:COUNT>` | run UUID and original expected resume count; repeatable, at most 25 | required |
| `--idempotency-key <KEY>` | stable batch key; reuse for interrupted retries | required |

Reports each run&#39;s outcome.

#### workflow stored pause

Stop future scheduled and event-triggered admissions

`gregale workflow stored pause --app <SLUG> [--env <ENV>] --name <NAME> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--expected-version <N>` | current stored workflow version | required |

#### workflow stored resume

Resume automatic scheduled and event-triggered admissions

`gregale workflow stored resume --app <SLUG> [--env <ENV>] --name <NAME> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--expected-version <N>` | current stored workflow version | required |

#### workflow stored revisions

Inspect immutable published snapshots

`gregale workflow stored revisions <list|show>`

##### workflow stored revisions list

List published revisions for a stored workflow

`gregale workflow stored revisions list --app <SLUG> [--env <ENV>] --name <NAME> [--limit <N>] [--offset <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--limit <N>` | page size (1..100, default 50) |  |
| `--offset <N>` | number of revisions to skip |  |

##### workflow stored revisions show

Inspect a revision or export its definition

`gregale workflow stored revisions show --app <SLUG> [--env <ENV>] --name <NAME> --revision <N> [--definition-out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--revision <N>` | published revision number | required |
| `--definition-out <PATH>` | export the definition as JSON to a new file |  |

#### workflow stored restore

Restore a published revision as a draft

`gregale workflow stored restore --app <SLUG> --name <NAME> --revision <N> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--name <NAME>` | stored workflow name | required |
| `--revision <N>` | published revision number to restore | required |
| `--expected-version <N>` | current version; use 0 if deleted | required |

#### workflow stored delete

Delete a stored workflow using its current version

`gregale workflow stored delete --app <SLUG> [--env <ENV>] --name <NAME> --expected-version <N> --yes [--restore-manifest]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--expected-version <N>` | current stored workflow version | required |
| `--yes` | required explicit confirmation of stored workflow deletion | required |
| `--restore-manifest` | allow the current YAML definition to own this stored workflow again |  |

#### workflow stored validate

Validate a stored workflow definition without saving it

`gregale workflow stored validate --app <SLUG> --file <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--file <PATH>` | YAML or JSON definition file | required |

#### workflow stored simulate

Trace a stored workflow with sample input and mocked outputs

`gregale workflow stored simulate --app <SLUG> --file <PATH> [--input-file-id <PATH=FILE_UUID>] [--input-file <PATH>] [--mock-outputs-file <PATH>] [--mock-item-outputs-file <PATH>] [--mock-attempts-file <PATH>] [--mock-item-attempts-file <PATH>] [--require-complete]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--file <PATH>` | YAML or JSON definition file | required |
| `--input-file-id <PATH=FILE_UUID>` | retained data file below context.input_dir (repeatable) |  |
| `--input-file <PATH>` | sample workflow input JSON file |  |
| `--mock-outputs-file <PATH>` | JSON object of action outputs keyed by step name |  |
| `--mock-item-outputs-file <PATH>` | JSON object of for_each output arrays keyed by step name |  |
| `--mock-attempts-file <PATH>` | JSON object of ordered attempt outcomes keyed by step name |  |
| `--mock-item-attempts-file <PATH>` | JSON object mapping loops and zero-based item indexes to attempt outcomes |  |
| `--require-complete` | fail if mocks leave steps unresolved |  |

Does not run steps.

#### workflow stored apply

Save a stored workflow definition as a draft

`gregale workflow stored apply --app <SLUG> [--env <ENV>] --file <PATH> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--file <PATH>` | YAML or JSON definition file | required |
| `--expected-version <N>` | current version; use 0 for a new draft | required |

#### workflow stored publish

Publish the current stored workflow draft

`gregale workflow stored publish --app <SLUG> [--env <ENV>] --name <NAME> --expected-version <N> [--take-over-manifest] [--scenarios <PATH>] [--require-coverage]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--env <ENV>` | project environment that holds the workflow (default production) (also --environment) |  |
| `--name <NAME>` | stored workflow name | required |
| `--expected-version <N>` | current version of the draft | required |
| `--take-over-manifest` | explicitly take over YAML ownership |  |
| `--scenarios <PATH>` | check scenarios against the saved draft before publishing |  |
| `--require-coverage` | require coverage before publishing (requires --scenarios) |  |

### workflow recover

Recover a saved Workflow run: observe or read diagnostics

`gregale workflow recover [--dry-run] [--run <UUID|PREFIX>] [--list] [--overview] [--current-connection] [--forget <UUID>] [--timeout <DURATION>] [--poll-interval <DURATION>] [--saved-workflow] [--latest] [--app <SLUG>] [--workflow <NAME>] [--diagnose]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview the selected run and action offline; no waiting, API access, or file writes |  |
| `--run <UUID|PREFIX>` | saved run UUID or unique prefix (at least 8 characters), resolved on the current profile/API |  |
| `--list` | list saved identifiers without API access |  |
| `--overview` | group recorded statuses into in progress, finished, and unavailable; retains records |  |
| `--current-connection` | filter --list or --overview by current profile and API; retain all records |  |
| `--forget <UUID>` | remove one local record only; requires its recorded API/profile, makes no requests |  |
| `--timeout <DURATION>` | maximum wait (default 10m) or overview duration (default 30s); positive |  |
| `--poll-interval <DURATION>` | poll interval (default 2s; 1s to 1h) |  |
| `--saved-workflow` | use the workflow name and recorded app from local defaults; excludes --workflow, --app, and --forget |  |
| `--latest` | select the most recently recorded workflow/app run from explicit selectors or --saved-workflow on the current profile/API |  |
| `--app <SLUG>` | filter local workflow records by exact recorded app on the current profile/API; supports --list and --overview |  |
| `--workflow <NAME>` | filter saved runs by exact Workflow name on the current profile/API; supports --list and --overview |  |
| `--diagnose` | read exact recorded workflow diagnostics; accepts --workflow and --run |  |

Examples:

```sh
gregale workflow recover --saved-workflow --latest --dry-run
gregale workflow recover --list
gregale workflow recover --workflow order-processing --overview
gregale workflow recover --workflow order-processing --diagnose
gregale workflow recover --run RUN_ID
```

### workflow schedule

history · replay · simulate

#### workflow schedule history

Inspect recurring workflow admission history

`gregale workflow schedule history --app <SLUG> [--platform-tenant-id <UUID>] [--cursor <UUID>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--platform-tenant-id <UUID>` | filter by tenant UUID |  |
| `--cursor <UUID>` | next cursor from the previous page |  |
| `--limit <N>` | maximum occurrences (1-200) |  |

#### workflow schedule replay

Replay eligible skipped occurrences with the current workflow

`gregale workflow schedule replay --app <SLUG> --occurrence-id <UUID> [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--occurrence-id <UUID>` | skipped occurrence UUID (repeat up to 20 times) | required |
| `--dry-run` | check skipped occurrences without replaying them |  |

Examples:

```sh
gregale workflow schedule replay --app billing --occurrence-id <uuid>
```

Normal quota applies.

#### workflow schedule simulate

Simulate upcoming fires and the next catch-up decision

`gregale workflow schedule simulate --app <SLUG> --workflow <NAME> [--at <RFC3339>] [--since <RFC3339>] [--count <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--workflow <NAME>` | schedule workflow name | required |
| `--at <RFC3339>` | hypothetical evaluator time |  |
| `--since <RFC3339>` | simulated previous evaluation time |  |
| `--count <N>` | upcoming fires to return (1..20, default 5) |  |

Examples:

```sh
gregale workflow schedule simulate --app billing --workflow nightly
gregale workflow schedule simulate --app billing --workflow nightly --at 2027-03-28T00:00:00Z --count 8
```

### workflow defaults

Show or manage project-local workflow recovery selectors

Examples:

```sh
gregale workflow defaults
gregale workflow defaults --help
```

#### workflow defaults set

Save a preferred workflow name and recorded app locally

`gregale workflow defaults set --app <SLUG> [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | recorded app slug for recovery; target existence is not checked | required |
| `--dry-run` | preview destination, before/after selectors, and proposed recovery readiness without saving |  |

Examples:

```sh
gregale workflow defaults set order-processing --app payments-api
gregale workflow defaults set order-processing --app payments-api --dry-run
```

#### workflow defaults show

Show saved workflow and app selectors and recovery readiness

`gregale workflow defaults show`

Includes the preference file path.

#### workflow defaults update

Change saved workflow selectors while preserving omitted settings

`gregale workflow defaults update [--app <SLUG>] [--dry-run] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | replace the saved recorded app selector |  |
| `--dry-run` | preview updated selectors and local recovery readiness without saving |  |

Examples:

```sh
gregale workflow defaults update --app billing-api --dry-run
gregale workflow defaults update nightly-report --dry-run
```

#### workflow defaults clear

Clear workflow recovery preferences without deleting run records

`gregale workflow defaults clear [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview saved selectors and removal effects without deleting files |  |

Examples:

```sh
gregale workflow defaults clear --dry-run
```

### workflow list

List workflow runs for an app

`gregale workflow list [--app <SLUG>] [--limit <N>] [--offset <N>] [--all] [--status <STATUS>] [--workflow-name <NAME>] [--created-after <RFC3339>] [--created-before <RFC3339>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (defaults to linked project app) |  |
| `--limit <N>` | page size (1..100) |  |
| `--offset <N>` | starting page offset |  |
| `--all` | walk all matching pages from the selected offset |  |
| `--status <STATUS>` | filter by workflow run status |  |
| `--workflow-name <NAME>` | filter by exact workflow name |  |
| `--created-after <RFC3339>` | inclusive RFC3339 creation-time start |  |
| `--created-before <RFC3339>` | inclusive RFC3339 creation-time end |  |

Examples:

```sh
gregale workflow list --workflow-name nightly-report --all
gregale workflow list --app billing --workflow-name paid-invoice --status failed
gregale workflow list --app billing --created-after 2026-10-01T00:00:00Z --created-before 2026-10-05T23:59:59Z
```

### workflow schedules

Inspect recurring workflow schedules and preview their next fires

`gregale workflow schedules [preview] --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |

#### workflow schedules preview

Simulate upcoming fires and the next catch-up decision

`gregale workflow schedules preview --app <SLUG> --workflow <NAME> [--at <RFC3339>] [--since <RFC3339>] [--count <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--workflow <NAME>` | schedule workflow name | required |
| `--at <RFC3339>` | hypothetical evaluator time |  |
| `--since <RFC3339>` | simulated previous evaluation time |  |
| `--count <N>` | upcoming fires to return (1..20, default 5) |  |

Examples:

```sh
gregale workflow schedule simulate --app billing --workflow nightly
gregale workflow schedule simulate --app billing --workflow nightly --at 2027-03-28T00:00:00Z --count 8
```

### workflow run

Trigger a new workflow run

`gregale workflow run [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [--app <slug>] [--input <JSON>] [--input-file <PATH|->] [--idempotency-key <KEY>] [--env <ENV>] <workflow-name>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | follow the accepted run to success without resubmitting |  |
| `--timeout <DURATION>` | wait deadline after acceptance (default 5m; requires --wait) |  |
| `--poll-interval <DURATION>` | wait read interval (default 2s; 1s to 1h; requires --wait) |  |
| `--app <slug>` | app slug (defaults to linked project app) |  |
| `--input <JSON>` | JSON input payload (default {}; excludes --input-file) |  |
| `--input-file <PATH|->` | read one JSON value from a file, or - for stdin; maximum 1 MiB; excludes --input |  |
| `--idempotency-key <KEY>` | stable key for retrying an uncertain run start |  |
| `--env <ENV>` | project environment whose live deployment runs it (default production) (also --environment) |  |

Examples:

```sh
gregale workflow run nightly-report --input-file input.json --wait
gregale workflow run nightly-report --input-file input.json
gregale workflow run nightly-report --input-file -
```

### workflow wait

Wait for an exact or latest workflow run to succeed

`gregale workflow wait [--app <SLUG>] [--workflow-name <NAME>] [--timeout <DURATION>] [--poll-interval <DURATION>] <run_id|latest>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app for latest (defaults to linked project app) |  |
| `--workflow-name <NAME>` | exact workflow name for latest (inferred when the app&#39;s recent runs share one) |  |
| `--timeout <DURATION>` | maximum wait (default 5m; positive) |  |
| `--poll-interval <DURATION>` | read interval (default 2s; 1s to 1h) |  |

Examples:

```sh
gregale workflow wait RUN_ID --timeout 5m
gregale workflow wait latest --workflow-name billing --timeout 5m
```

Exits nonzero on failure or timeout.

### workflow status

Show details of a workflow run

`gregale workflow status [--check] [--interactive] [--app <slug>] [--workflow-name <NAME>] [<run_id|latest>]`

| Flag | Meaning | |
|---|---|---|
| `--check` | exit 0 only for a succeeded, non-cancelled run (explicit read only) |  |
| `--interactive` | choose a run for inspection |  |
| `--app <slug>` | app for latest or interactive selection (defaults to linked project app) |  |
| `--workflow-name <NAME>` | exact workflow name for latest (inferred when the app&#39;s recent runs share one) |  |

Examples:

```sh
gregale workflow status RUN_ID --check
gregale workflow status latest --workflow-name nightly-report
gregale workflow status --interactive
gregale workflow status --app billing --interactive
gregale workflow status <run_id>
```

### workflow diagnose

Inspect queue reasons and preview recovery without changing the run

`gregale workflow diagnose [--app <SLUG>] [--workflow-name <NAME>] <run_id|latest>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug for latest (defaults to linked project app) |  |
| `--workflow-name <NAME>` | exact workflow name for latest (inferred when the app&#39;s recent runs share one) |  |

Examples:

```sh
gregale workflow diagnose latest --workflow-name nightly-report
gregale workflow diagnose <run_id>
gregale --json workflows diagnose <run_id>
```

### workflow steps

List steps for an exact or latest workflow run

`gregale workflow steps [--failed-only] [--app <SLUG>] [--workflow-name <NAME>] <run_id|latest>`

| Flag | Meaning | |
|---|---|---|
| `--failed-only` | show only failed steps with inspection commands |  |
| `--app <SLUG>` | app slug for latest (defaults to linked project app) |  |
| `--workflow-name <NAME>` | exact workflow name for latest (inferred when the app&#39;s recent runs share one) |  |

Examples:

```sh
gregale workflow steps latest --workflow-name billing --failed-only
gregale workflow steps latest --workflow-name nightly-report
```

### workflow attempts

List a step&#39;s retry attempts and managed effect delivery

`gregale workflow attempts [--failed-only] [--app <SLUG>] [--workflow-name <NAME>] <run_id|latest> <step_name>`

| Flag | Meaning | |
|---|---|---|
| `--failed-only` | show only failed attempts |  |
| `--app <SLUG>` | app for latest (defaults to linked project app) |  |
| `--workflow-name <NAME>` | exact workflow name for latest (inferred when the app&#39;s recent runs share one) |  |

Examples:

```sh
gregale workflow attempts latest charge-card --workflow-name billing --failed-only
gregale workflow attempts latest charge-card --workflow-name billing
```

### workflow retry

Retry one safely resumable failed HTTP step

`gregale workflow retry [--interactive] [--app <slug>] [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] [<run_id>] [<step_name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a run; preview and confirm changes for retry or cancel |  |
| `--app <slug>` | app for interactive run selection (otherwise use linked app or picker) |  |
| `--wait` | follow the retried run to success (explicit run and step only) |  |
| `--timeout <DURATION>` | wait deadline after retry acceptance (default 5m; requires --wait) |  |
| `--poll-interval <DURATION>` | wait read interval (default 2s; 1s to 1h; requires --wait) |  |

Examples:

```sh
gregale workflow retry --app billing --interactive
gregale workflow retry <run_id> <step_name>
gregale workflow retry RUN_ID STEP_NAME --wait
```

### workflow resume

Resume eligible failed actions in a workflow run

`gregale workflow resume [--wait] [--timeout <DURATION>] [--poll-interval <DURATION>] --expected-resume-count <N> [--idempotency-key <KEY>] <run_id>`

| Flag | Meaning | |
|---|---|---|
| `--wait` | follow the resumed run to success without another resume request |  |
| `--timeout <DURATION>` | wait deadline after resume acceptance (default 5m; requires --wait) |  |
| `--poll-interval <DURATION>` | wait read interval (default 2s; 1s to 1h; requires --wait) |  |
| `--expected-resume-count <N>` | current resume_count shown by workflows status | required |
| `--idempotency-key <KEY>` | stable key for retrying the same resume request |  |

Examples:

```sh
gregale workflow resume RUN_ID --expected-resume-count 1 --wait
```

### workflow resumes

List continuation history for an exact or latest workflow run

`gregale workflow resumes [--app <SLUG>] [--workflow-name <NAME>] <run_id|latest>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app for latest (defaults to linked project app) |  |
| `--workflow-name <NAME>` | exact workflow name for latest (inferred when the app&#39;s recent runs share one) |  |

Examples:

```sh
gregale workflow resumes latest --workflow-name billing
```

### workflow cancel

Cancel an active workflow run

`gregale workflow cancel [--interactive] [--app <slug>] [--dry-run] [--queued] [<run_id>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a run; preview and confirm changes for retry or cancel |  |
| `--app <slug>` | app for interactive run selection (otherwise use linked app or picker) |  |
| `--dry-run` | with --queued: show the runs it would cancel (with it: --workflow-name, --run-id) |  |
| `--queued` | cancel selected runs that are still pending and never started (with it: --workflow-name, --run-id, --yes) |  |

Examples:

```sh
gregale workflow cancel --app billing --interactive
gregale workflow cancel <run_id>
```

### workflow events

Send external event to a workflow run

`gregale workflow events [--payload <JSON>] [--payload-file <PATH|->] <run_id> <event_name>`

| Flag | Meaning | |
|---|---|---|
| `--payload <JSON>` | JSON event payload (default {}; excludes --payload-file) |  |
| `--payload-file <PATH|->` | read one JSON value from a file, or - for stdin; request maximum 1 MiB; excludes --payload |  |

Examples:

```sh
gregale workflow events RUN_ID approved --payload-file approval.json
gregale workflow events RUN_ID approved --payload-file -
```


## webhook

Register webhooks and deliver events to them

`gregale webhook [<subcommand>]`

### webhook secret

Rotate the webhook signing secret

#### webhook secret rotate

Rotate the webhook signing secret

`gregale webhook secret rotate --app <slug> [--secret <VALUE>] [--from-stdin] <webhook-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--secret <VALUE>` | replacement HMAC-SHA256 secret |  |
| `--from-stdin` | read the replacement secret from stdin |  |

### webhook account

Manage one release receiver across all account apps

#### webhook account secret

Replace the signing secret

`gregale webhook account secret <rotate>`

##### webhook account secret rotate

Replace the signing secret

`gregale webhook account secret rotate [--secret <VALUE>] [--from-stdin] <id>`

| Flag | Meaning | |
|---|---|---|
| `--secret <VALUE>` | signing secret (prefer --from-stdin) |  |
| `--from-stdin` | read the signing secret from stdin; mutually exclusive with --secret |  |

Read it with --from-stdin, or pass --secret.

#### webhook account list

List account release receivers

`gregale webhook account list`

#### webhook account create

Create a receiver; omitted signing secret is generated and shown once

`gregale webhook account create --target-url <URL> --event <EVENT>... [--secret <VALUE>] [--from-stdin] [--retry-policy <POLICY>] [--delivery-format <FORMAT>]`

| Flag | Meaning | |
|---|---|---|
| `--target-url <URL>` | HTTPS receiver URL | required |
| `--event <EVENT>` | distinct account event (repeatable) | required; one of `deployment.live` · `deployment.failed` · `rollout.completed` · `rollout.aborted` · `environment.gitops.changed` · `agent.approval.requested` · `agent.approval.approved` · `agent.approval.denied` · `agent.connection.paused` · `execution.finished` · `execution.budget.threshold` · `execution.pipeline.finished` · `sandbox.ready` · `sandbox.paused` · `sandbox.resumed` · `sandbox.ended` · `sandbox.job.finished` · `sandbox.action.finished` · `sandbox.recording.finished` · `sandbox.pipeline.finished` · `sandbox.pipeline.superseded` · `sandbox.stage.retry_scheduled` · `sandbox.pipeline.budget_exceeded` |
| `--secret <VALUE>` | signing secret (prefer --from-stdin) |  |
| `--from-stdin` | read the signing secret from stdin; mutually exclusive with --secret |  |
| `--retry-policy <POLICY>` | delivery retry policy | one of `default` · `aggressive` · `none` |
| `--delivery-format <FORMAT>` | delivery envelope | one of `json` · `cloudevents` |

Examples:

```sh
gregale webhook account add --target-url https://ops.example.com/hooks --event deployment.live --event deployment.failed
gregale webhook account add --target-url https://agents.example.com/hooks --event sandbox.job.finished --event sandbox.ended
```

Account events are release, Run and sandbox events (sandbox.ready, sandbox.paused, sandbox.resumed, sandbox.ended, sandbox.job.finished, sandbox.action.finished, sandbox.recording.finished, sandbox.pipeline.finished, sandbox.pipeline.superseded, sandbox.stage.retry_scheduled, sandbox.pipeline.budget_exceeded). A filter names up to 24.

#### webhook account get

Show one receiver with a masked signing secret

`gregale webhook account get <id>`

#### webhook account update

Update a receiver

`gregale webhook account update [--target-url <URL>] [--event <EVENT>]... [--enable] [--disable] [--secret <VALUE>] [--from-stdin] [--retry-policy <POLICY>] [--delivery-format <FORMAT>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--target-url <URL>` | replacement HTTPS receiver URL |  |
| `--event <EVENT>` | replacement account event filter (repeatable) | one of `deployment.live` · `deployment.failed` · `rollout.completed` · `rollout.aborted` · `environment.gitops.changed` · `agent.approval.requested` · `agent.approval.approved` · `agent.approval.denied` · `agent.connection.paused` · `execution.finished` · `execution.budget.threshold` · `execution.pipeline.finished` · `sandbox.ready` · `sandbox.paused` · `sandbox.resumed` · `sandbox.ended` · `sandbox.job.finished` · `sandbox.action.finished` · `sandbox.recording.finished` · `sandbox.pipeline.finished` · `sandbox.pipeline.superseded` · `sandbox.stage.retry_scheduled` · `sandbox.pipeline.budget_exceeded` |
| `--enable` | enable the receiver; mutually exclusive with --disable |  |
| `--disable` | disable the receiver; mutually exclusive with --enable |  |
| `--secret <VALUE>` | signing secret (prefer --from-stdin) |  |
| `--from-stdin` | read the signing secret from stdin; mutually exclusive with --secret |  |
| `--retry-policy <POLICY>` | delivery retry policy | one of `default` · `aggressive` · `none` |
| `--delivery-format <FORMAT>` | delivery envelope | one of `json` · `cloudevents` |

#### webhook account delete

Delete a receiver

`gregale webhook account delete [--yes] <id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | accepted for consistency; rm does not prompt |  |

#### webhook account deliveries

Page through receiver deliveries

`gregale webhook account deliveries [--page-size <N>] [--page-token <CURSOR>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--page-size <N>` | delivery page size (1..100, default 50) |  |
| `--page-token <CURSOR>` | opaque delivery cursor |  |

#### webhook account retry

Retry one failed delivery

`gregale webhook account retry <id> <delivery-id>`

### webhook list

List an app&#39;s webhooks

`gregale webhook list [--app <slug>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (alternative to the positional) |  |

The app defaults to the linked one.

### webhook create

Add a webhook

`gregale webhook create --app <slug> --target-url <URL> [--event <EVENT>] [--retry-policy <POLICY>] [--delivery-format <FORMAT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--target-url <URL>` | http(s) target URL (https recommended: deliveries are signed, not encrypted) | required |
| `--event <EVENT>` | event to deliver (repeat) |  |
| `--retry-policy <POLICY>` | default\|aggressive\|none |  |
| `--delivery-format <FORMAT>` | json\|cloudevents |  |

### webhook get

Show one webhook

`gregale webhook get --app <slug> <webhook-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |

### webhook update

Update one webhook

`gregale webhook update --app <slug> [--target-url <URL>] [--retry-policy <POLICY>] [--delivery-format <FORMAT>] [--enable] [--disable] <id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--target-url <URL>` | new http(s) target URL |  |
| `--retry-policy <POLICY>` | new retry policy | one of `default` · `aggressive` · `none` |
| `--delivery-format <FORMAT>` | new delivery format | one of `json` · `cloudevents` |
| `--enable` | enable the webhook |  |
| `--disable` | disable the webhook |  |

### webhook delete

Delete one webhook

`gregale webhook delete --app <slug> [--yes] <id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |
| `--yes` | accepted for consistency; rm does not prompt |  |

### webhook deliveries

Show the delivery ledger

`gregale webhook deliveries --app <SLUG> [--status <STATUS>] [--limit <N>] [--page-size <N>] [--cursor <CURSOR>] [--page-token <CURSOR>] [--all] <id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--status <STATUS>` | filter delivery status | one of `pending` · `in_flight` · `succeeded` · `failed` · `dead` |
| `--limit <N>` | page size (1..100, default 50) |  |
| `--page-size <N>` | alias for --limit |  |
| `--cursor <CURSOR>` | opaque continuation cursor |  |
| `--page-token <CURSOR>` | alias for --cursor |  |
| `--all` | walk every page using --limit and --cursor |  |

### webhook retry

Retry a failed delivery

`gregale webhook retry --app <slug> <webhook-id> <delivery-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug | required |

### webhook inbound

List, re-key or delete a function&#39;s inbound webhook endpoints

update reads the provider&#39;s new signing secret from stdin or a variable, never an argument.

A redeploy replaces an existing endpoint&#39;s signing secret with its signing_secret_env value only when GREGALE_APPLY_WEBHOOK_SECRETS=1 is set; otherwise use update.

#### webhook inbound list

List the app&#39;s inbound webhook endpoints

`gregale webhook inbound list [--app <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked one) |  |

#### webhook inbound update

Replace an endpoint&#39;s signing secret

`gregale webhook inbound update [--app <slug>] [--from-stdin] [--secret-env <NAME>] <endpoint-id-or-name>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked one) |  |
| `--from-stdin` | read the new signing secret from stdin |  |
| `--secret-env <NAME>` | read the new signing secret from this variable |  |

#### webhook inbound delete

Delete an endpoint; its URL then answers 404

`gregale webhook inbound delete [--app <slug>] [--yes] <endpoint-id-or-name>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked one) |  |
| `--yes` | accepted for consistency; delete does not prompt |  |


## metric

Show app metrics, request breakdowns and the service map

`gregale metric [<subcommand>] [<slug>] [--range <WINDOW>] [--account] [--custom <NAME>]`

| Flag | Meaning | |
|---|---|---|
| `--range <WINDOW>` | window (5m\|15m\|1h\|6h\|24h\|7d\|15d) | one of `5m` · `15m` · `1h` · `6h` · `24h` · `7d` · `15d` |
| `--account` | account-wide roll-up |  |
| `--custom <NAME>` | history of one pushed custom metric (ranges 1h\|6h\|24h\|7d\|15d) |  |

### metric requests

Break down past requests by route, country, referrer or status

`gregale metric requests [--since <WINDOW>] [--until <TIMESTAMP>] [--by <DIMENSION>] [--status <STATUS>] [--compare] [--range <WINDOW>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--since <WINDOW>` | lookback window |  |
| `--until <TIMESTAMP>` | exclusive RFC3339 end |  |
| `--by <DIMENSION>` | grouping dimension | one of `route` · `country` · `referrer_host` · `ua_family` · `status` · `consumer_id` |
| `--status <STATUS>` | only requests answered with this status code or class, such as 404 or 5xx (with --by route or status) |  |
| `--compare` | compare with the previous window of the same length |  |
| `--range <WINDOW>` | lookback window; same as --since (gregale metric --range) |  |

### metric resources

Show which routes an app&#39;s memory and CPU peaks come from

`gregale metric resources [--since <WINDOW>] [--range <WINDOW>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--since <WINDOW>` | lookback window, at most 336h |  |
| `--range <WINDOW>` | lookback window; same as --since (gregale metric --range) |  |


## debug

Inspect requests, traces, issues, profiles and regressions

`gregale debug [<subcommand>] [flags] <slug> [<request-id>]`

### debug issue

Group failures into issues and track ownership and resolution

`gregale debug issue [releases|token|impact-alert|ownership-rule|frequency|lifecycle-alert|compound-alert|source-map|list|get|assign|resolve|reopen|ignore|merge|split|tickets|links|teams|codeowners|views|delete|update] [--app <SLUG>] [--release <UUID>] [--state <STATE>] [--env <ENV>] [--cursor <CURSOR>] [--release-cursor <CURSOR>] [--activity-cursor <CURSOR>] [--team <UUID>] [--assignee <OWNER>] [--sort <ORDER>] [--tag <KEY=VALUE>] [--min-customers <N>] [--since <RFC3339>] [--until <RFC3339>] [--name <NAME>] [--expires-in <D>] [--rules-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug |  |
| `--release <UUID>` | fixed or token-bound deployment (also --deployment) |  |
| `--state <STATE>` | filter issue state |  |
| `--env <ENV>` | environment filter (also --environment) |  |
| `--cursor <CURSOR>` | issue-list or occurrence cursor |  |
| `--release-cursor <CURSOR>` | release history cursor |  |
| `--activity-cursor <CURSOR>` | activity history cursor |  |
| `--team <UUID>` | team assignment or shared inbox |  |
| `--assignee <OWNER>` | list filter me, unassigned, or account UUID; assignment owner UUID |  |
| `--sort <ORDER>` | list order: recent or impact by verified customers in 24h |  |
| `--tag <KEY=VALUE>` | allowed operational tag filter over retained occurrences in 24h |  |
| `--min-customers <N>` | issue list threshold, or impact-alert policy threshold (0 disables) |  |
| `--since <RFC3339>` | impact window start |  |
| `--until <RFC3339>` | ignore until |  |
| `--name <NAME>` | credential name |  |
| `--expires-in <D>` | credential lifetime |  |
| `--rules-file <PATH>` | ownership-rules JSON policy file to replace rules; use - for stdin |  |

Examples:

```sh
gregale debug issue list --app my-api
gregale debug issue list --app my-api --assignee me
gregale debug issue list --app my-api --assignee unassigned
gregale debug issue list --app my-api --sort impact
gregale debug issue impact-alert --app my-api --min-customers 5
gregale debug issue ownership-rules --app my-api
gregale debug issue ownership-rules --app my-api --rules-file issue-routing.json
gregale debug issue get ISSUE_ID --app my-api
gregale debug issue resolve ISSUE_ID --app my-api --release DEPLOYMENT_ID
```

#### debug issue releases

Compare observed request health and Issues across deployments

`gregale debug issue releases <compare>`

##### debug issue releases compare

Compare observed request health and Issues across deployments

`gregale debug issue releases compare --app <SLUG> --baseline <UUID> --candidate <UUID> [--environment <NAME>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--baseline <UUID>` |  | required |
| `--candidate <UUID>` |  | required |
| `--environment <NAME>` |  |  |

#### debug issue token

create · revoke · list

`gregale debug issue token <create|revoke|list>`

##### debug issue token create

Create a deployment-bound ingest credential for outside reporters

`gregale debug issue token create --app <SLUG> --release <UUID|vN> [--name <NAME>] [--expires-in <D>] [--env <ENV>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--release <UUID|vN>` | deployment UUID or vN the credential is bound to (also --deployment) | required |
| `--name <NAME>` | token name (default issues) |  |
| `--expires-in <D>` | token lifetime, at most 90 days (default 24h) |  |
| `--env <ENV>` | project release environment (alias --env; default application) (also --environment) |  |

##### debug issue token revoke

Revoke an ingest credential

`gregale debug issue token revoke --app <SLUG> <token-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |

##### debug issue token list

List ingest credentials

`gregale debug issue token list --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |

#### debug issue impact-alert

Read or configure customer-impact alert threshold

`gregale debug issue impact-alert [get|set] --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |

##### debug issue impact-alert get

Read or configure customer-impact alert threshold

`gregale debug issue impact-alert get --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |

##### debug issue impact-alert set

Read or configure customer-impact alert threshold

`gregale debug issue impact-alert set --app <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |

#### debug issue ownership-rule

get · set

`gregale debug issue ownership-rule <get|set>`

##### debug issue ownership-rule get

Read or replace automatic assignment rules

`gregale debug issue ownership-rule get --app <SLUG> [--rules-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--rules-file <PATH>` | JSON policy file to replace rules; use - for stdin |  |

##### debug issue ownership-rule set

Read or replace automatic assignment rules

`gregale debug issue ownership-rule set --app <SLUG> [--rules-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--rules-file <PATH>` | JSON policy file to replace rules; use - for stdin |  |

#### debug issue frequency

get · set

`gregale debug issue frequency <get|set>`

##### debug issue frequency get

Read or replace event-rate alert rules

`gregale debug issue frequency get --app <SLUG> [--rules-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--rules-file <PATH>` | JSON {&#34;rules&#34;: [...]} to replace the rules; use - for stdin |  |

##### debug issue frequency set

Read or replace event-rate alert rules

`gregale debug issue frequency set --app <SLUG> [--rules-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--rules-file <PATH>` | JSON {&#34;rules&#34;: [...]} to replace the rules; use - for stdin |  |

#### debug issue lifecycle-alert

Read, save or preview new-issue/regression alert filters

`gregale debug issue lifecycle-alert [get|set] --app <SLUG> [--environments <ENVS>] [--cooldown-seconds <N>] [--expected-revision <N>] [--issue <UUID>] [--event <EVENT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--environments <ENVS>` | comma-separated exact names; empty means all |  |
| `--cooldown-seconds <N>` | shared cooldown; zero disables throttling |  |
| `--expected-revision <N>` | required when saving |  |
| `--issue <UUID>` | existing issue for draft preview |  |
| `--event <EVENT>` | created or regressed for preview |  |

##### debug issue lifecycle-alert get

Read the alert filters

`gregale debug issue lifecycle-alert get --app <SLUG> [--environments <ENVS>] [--cooldown-seconds <N>] [--expected-revision <N>] [--issue <UUID>] [--event <EVENT>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--environments <ENVS>` | comma-separated exact names; empty means all |  |
| `--cooldown-seconds <N>` | shared cooldown; zero disables throttling |  |
| `--expected-revision <N>` | required when saving |  |
| `--issue <UUID>` | existing issue for draft preview |  |
| `--event <EVENT>` | created or regressed for preview |  |

##### debug issue lifecycle-alert set

Save the alert filters

`gregale debug issue lifecycle-alert set --app <SLUG> [--environments <ENVS>] [--cooldown-seconds <N>] [--expected-revision <N>] [--issue <UUID>] [--event <EVENT>] [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--environments <ENVS>` | comma-separated exact names; empty means all |  |
| `--cooldown-seconds <N>` | shared cooldown; zero disables throttling |  |
| `--expected-revision <N>` | required when saving |  |
| `--issue <UUID>` | existing issue for draft preview |  |
| `--event <EVENT>` | created or regressed for preview |  |
| `--dry-run` | show the alerts the draft filters would send without saving them |  |

#### debug issue compound-alert

Manage and preview shared-window event and customer conditions

`gregale debug issue compound-alert [get|set|delete] --app <SLUG> [--key <KEY>] [--env <NAME>] [--minimum-events <N>] [--minimum-customers <N>] [--window-seconds <N>] [--cooldown-seconds <N>] [--enabled[=true|false]] [--expected-revision <N>] [--issue <UUID>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--key <KEY>` | stable rule key |  |
| `--env <NAME>` | exact environment; empty matches all (also --environment) |  |
| `--minimum-events <N>` | event threshold in the shared window |  |
| `--minimum-customers <N>` | verified distinct customer threshold in the shared window |  |
| `--window-seconds <N>` |  |  |
| `--cooldown-seconds <N>` |  |  |
| `--enabled[=true|false]` | use --enabled=false to disable a saved rule | one of `true` · `false` |
| `--expected-revision <N>` | required for save/remove |  |
| `--issue <UUID>` | existing issue for an unsaved preview |  |

##### debug issue compound-alert get

Read the compound rules

`gregale debug issue compound-alert get --app <SLUG> [--key <KEY>] [--env <NAME>] [--minimum-events <N>] [--minimum-customers <N>] [--window-seconds <N>] [--cooldown-seconds <N>] [--enabled[=true|false]] [--expected-revision <N>] [--issue <UUID>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--key <KEY>` | stable rule key |  |
| `--env <NAME>` | exact environment; empty matches all (also --environment) |  |
| `--minimum-events <N>` | event threshold in the shared window |  |
| `--minimum-customers <N>` | verified distinct customer threshold in the shared window |  |
| `--window-seconds <N>` |  |  |
| `--cooldown-seconds <N>` |  |  |
| `--enabled[=true|false]` | use --enabled=false to disable a saved rule | one of `true` · `false` |
| `--expected-revision <N>` | required for save/remove |  |
| `--issue <UUID>` | existing issue for an unsaved preview |  |

##### debug issue compound-alert set

Save a compound rule

`gregale debug issue compound-alert set --app <SLUG> [--key <KEY>] [--env <NAME>] [--minimum-events <N>] [--minimum-customers <N>] [--window-seconds <N>] [--cooldown-seconds <N>] [--enabled[=true|false]] [--expected-revision <N>] [--issue <UUID>] [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--key <KEY>` | stable rule key |  |
| `--env <NAME>` | exact environment; empty matches all (also --environment) |  |
| `--minimum-events <N>` | event threshold in the shared window |  |
| `--minimum-customers <N>` | verified distinct customer threshold in the shared window |  |
| `--window-seconds <N>` |  |  |
| `--cooldown-seconds <N>` |  |  |
| `--enabled[=true|false]` | use --enabled=false to disable a saved rule | one of `true` · `false` |
| `--expected-revision <N>` | required for save/remove |  |
| `--issue <UUID>` | existing issue for an unsaved preview |  |
| `--dry-run` | preview the rule against retained events without saving it |  |

##### debug issue compound-alert delete

Remove a compound rule

`gregale debug issue compound-alert delete --app <SLUG> [--key <KEY>] [--env <NAME>] [--minimum-events <N>] [--minimum-customers <N>] [--window-seconds <N>] [--cooldown-seconds <N>] [--enabled[=true|false]] [--expected-revision <N>] [--issue <UUID>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--key <KEY>` | stable rule key |  |
| `--env <NAME>` | exact environment; empty matches all (also --environment) |  |
| `--minimum-events <N>` | event threshold in the shared window |  |
| `--minimum-customers <N>` | verified distinct customer threshold in the shared window |  |
| `--window-seconds <N>` |  |  |
| `--cooldown-seconds <N>` |  |  |
| `--enabled[=true|false]` | use --enabled=false to disable a saved rule | one of `true` · `false` |
| `--expected-revision <N>` | required for save/remove |  |
| `--issue <UUID>` | existing issue for an unsaved preview |  |

#### debug issue source-map

Publish, inspect or retire deployment mapping artifacts

`gregale debug issue source-map [get|publish|retire] --app <SLUG> --deployment <UUID> [--directory <PATH>] [--manifest-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--deployment <UUID>` |  | required |
| `--directory <PATH>` | deployed directory corresponding to the build scan root |  |
| `--manifest-file <PATH>` | portable source-map manifest file |  |

##### debug issue source-map get

Show a deployment&#39;s mapping artifact

`gregale debug issue source-map get --app <SLUG> --deployment <UUID> [--directory <PATH>] [--manifest-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--deployment <UUID>` |  | required |
| `--directory <PATH>` | deployed directory corresponding to the build scan root |  |
| `--manifest-file <PATH>` | portable source-map manifest file |  |

##### debug issue source-map publish

Publish a deployment&#39;s mapping artifact

`gregale debug issue source-map publish --app <SLUG> --deployment <UUID> [--directory <PATH>] [--manifest-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--deployment <UUID>` |  | required |
| `--directory <PATH>` | deployed directory corresponding to the build scan root |  |
| `--manifest-file <PATH>` | portable source-map manifest file |  |

##### debug issue source-map retire

Retire a deployment&#39;s mapping artifact

`gregale debug issue source-map retire --app <SLUG> --deployment <UUID> [--directory <PATH>] [--manifest-file <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--deployment <UUID>` |  | required |
| `--directory <PATH>` | deployed directory corresponding to the build scan root |  |
| `--manifest-file <PATH>` | portable source-map manifest file |  |

#### debug issue list

List grouped issues

`gregale debug issue list --app <SLUG> [--all] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--all` | follow every page |  |
| `--limit <N>` | stop after N issues, following pages as needed |  |

#### debug issue get

Read evidence and release history

`gregale debug issue get --app <SLUG> [--interactive] [--since <TIME|DURATION>] [<issue-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--interactive` | browse issues by state and order, then inspect one |  |
| `--since <TIME|DURATION>` | evidence window start, such as 7d (default: last 24h) |  |

Examples:

```sh
gregale debug issue get --app my-api --interactive
gregale debug issue get --app <SLUG> <issue-id>
```

#### debug issue assign

Assign an issue to an account or team

`gregale debug issue assign --app <SLUG> [--interactive] [--team <UUID>] [--assignee <UUID>] [<issue-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--interactive` | choose an open issue, assign to yourself or unassign, and confirm ownership |  |
| `--team <UUID>` | team assignment or shared inbox |  |
| `--assignee <UUID>` | owner account UUID (empty unassigns) |  |

Examples:

```sh
gregale debug issue assign --app my-api --interactive
```

#### debug issue resolve

Resolve in a deployment

`gregale debug issue resolve --app <SLUG> [--interactive] [--release <UUID|vN>] [<issue-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--interactive` | choose an open issue and fixing release, then confirm resolution |  |
| `--release <UUID|vN>` | fixing deployment UUID or vN revision (required unless interactive) (also --deployment) |  |

Examples:

```sh
gregale debug issue resolve --app my-api --interactive
```

#### debug issue reopen

Reopen an issue

`gregale debug issue reopen --app <SLUG> [--interactive] [<issue-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--interactive` | choose a resolved or ignored issue, review its state, and confirm reopening |  |

Examples:

```sh
gregale debug issue reopen --app my-api --interactive
```

#### debug issue ignore

Ignore until a timestamp

`gregale debug issue ignore --app <SLUG> [--interactive] [--until <RFC3339>] [<issue-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--interactive` | choose an open issue and duration, then confirm expiry |  |
| `--until <RFC3339>` | ignore until RFC3339 (required unless interactive) |  |

Examples:

```sh
gregale debug issue ignore --app my-api --interactive
```

#### debug issue merge

Merge an issue into another issue group

`gregale debug issue merge --app <SLUG> --target <UUID> <issue-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--target <UUID>` | destination issue UUID | required |

#### debug issue split

Split an original group back out of an issue

`gregale debug issue split --app <SLUG> --member <UUID> <issue-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--member <UUID>` | original group UUID to split out | required |

#### debug issue tickets

Create tracker tickets or preview and apply lifecycle sync

`gregale debug issue tickets --app <SLUG> --issue <UUID> [--provider <PROVIDER>] [--target <TARGET>] [--title <TEXT>] [--request-id <UUID>] [--description <TEXT>] [--token-env <NAME>] [--journal-dir <PATH>] [--recover-url <URL>] [--recover] [--link <UUID>] [--direction <push|pull|outbound|inbound|both>] [--apply] [--deployment <UUID>] [--linear-state <UUID>] [--webhook-secret-env <NAME>] [--linear-open-state <UUID>] [--linear-resolved-state <UUID>] [--native] [--enable] [--disable] [--connect] [--disconnect] [--team <UUID>] <create|sync|auto-sync|linear-connection>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--issue <UUID>` |  | required |
| `--provider <PROVIDER>` |  |  |
| `--target <TARGET>` |  |  |
| `--title <TEXT>` |  |  |
| `--request-id <UUID>` |  |  |
| `--description <TEXT>` |  |  |
| `--token-env <NAME>` |  |  |
| `--journal-dir <PATH>` |  |  |
| `--recover-url <URL>` |  |  |
| `--recover` |  |  |
| `--link <UUID>` |  |  |
| `--direction <push|pull|outbound|inbound|both>` |  |  |
| `--apply` |  |  |
| `--deployment <UUID>` |  |  |
| `--linear-state <UUID>` |  |  |
| `--webhook-secret-env <NAME>` |  |  |
| `--linear-open-state <UUID>` |  |  |
| `--linear-resolved-state <UUID>` |  |  |
| `--native` |  |  |
| `--enable` |  |  |
| `--disable` |  |  |
| `--connect` |  |  |
| `--disconnect` |  |  |
| `--team <UUID>` |  |  |

#### debug issue links

Manage GitHub and Linear tracker references

`gregale debug issue links --app <SLUG> --issue <UUID> [--url <URL>] [--title <TEXT>] [--link <UUID>] [--cursor <CURSOR>] <list|save|delete>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--issue <UUID>` |  | required |
| `--url <URL>` |  |  |
| `--title <TEXT>` |  |  |
| `--link <UUID>` |  |  |
| `--cursor <CURSOR>` |  |  |

#### debug issue teams

Manage team members and shared inboxes

`gregale debug issue teams --app <SLUG> [--key <KEY>] [--name <NAME>] [--members <UUID,UUID>] [--cursor <CURSOR>] <list|get|save|delete|inbox>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--key <KEY>` |  |  |
| `--name <NAME>` |  |  |
| `--members <UUID,UUID>` |  |  |
| `--cursor <CURSOR>` |  |  |

#### debug issue codeowners

Preview or replace ownership rules from a bounded CODEOWNERS subset

`gregale debug issue codeowners --file <PATH> --bindings-file <PATH> --source-root <PATH> [--app <SLUG>] [--replace] <preview|apply>`

| Flag | Meaning | |
|---|---|---|
| `--file <PATH>` |  | required |
| `--bindings-file <PATH>` |  | required |
| `--source-root <PATH>` |  | required |
| `--app <SLUG>` |  |  |
| `--replace` | explicitly replace the existing policy |  |

#### debug issue views

Manage and apply shared saved issue inbox filters

`gregale debug issue views --app <SLUG> [--key <KEY>] [--name <NAME>] [--state <STATE>] [--environment <NAME>] [--team <UUID>] [--assignee <OWNER>] [--sort <ORDER>] [--min-customers <N>] [--tag <KEY=VALUE>] [--cursor <CURSOR>] <list|get|save|delete|apply>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` |  | required |
| `--key <KEY>` |  |  |
| `--name <NAME>` |  |  |
| `--state <STATE>` |  |  |
| `--environment <NAME>` |  |  |
| `--team <UUID>` | team assignment or shared inbox |  |
| `--assignee <OWNER>` |  |  |
| `--sort <ORDER>` |  |  |
| `--min-customers <N>` |  |  |
| `--tag <KEY=VALUE>` |  |  |
| `--cursor <CURSOR>` |  |  |

#### debug issue delete

Delete an issue and its retained events

`gregale debug issue delete --app <SLUG> --yes <issue-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | application slug | required |
| `--yes` | confirm the delete | required |

#### debug issue update

Atomically triage up to 50 selected issue groups

`gregale debug issue update --issues <ISSUES>`

| Flag | Meaning | |
|---|---|---|
| `--issues <ISSUES>` | triage up to 50 selected issue groups at once (with --action) (with it: --app, --action, --team, --assignee, --deployment, --until) | required |

### debug incident

advance · note

#### debug incident advance

Advance a saved incident by one step

`gregale debug incident advance [--incident-dir <DIR>] [--latest] [--actionable] [--root <DIR>] [--app <SLUG>] [--env <ENV>] [--after <RFC3339>] [--rollback-operation <UUID>] [--follow-replacement <DEPLOYMENT_ID>] [--wait <DURATION>] [--save-on-failure] [--for-follow-up <NOTE_ID>] [--dry-run] [--expect-plan <SHA256>]`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | private directory containing the saved incident |  |
| `--latest` | select the newest saved incident for the app and environment |  |
| `--actionable` | select the newest unresolved incident whose next step is available now (requires --latest) |  |
| `--root <DIR>` | directory to search with --latest (defaults to the current directory) |  |
| `--app <SLUG>` | app slug for --latest (defaults to linked context) |  |
| `--env <ENV>` | environment for --latest (also --environment) |  |
| `--after <RFC3339>` | recorded change completion time |  |
| `--rollback-operation <UUID>` | exact rollback operation UUID (exclusive with --after) |  |
| `--follow-replacement <DEPLOYMENT_ID>` | verify an exact deployment from the saved replacement candidates |  |
| `--wait <DURATION>` | maximum time to wait for the next capture or verification |  |
| `--save-on-failure` | collect and save evidence after a failed replacement check |  |
| `--for-follow-up <NOTE_ID>` | record verification as progress on an open follow-up in --incident-dir |  |
| `--dry-run` | preview the selected incident and next step offline |  |
| `--expect-plan <SHA256>` | continue only if the fingerprint from a dry-run preview still matches |  |

Examples:

```sh
gregale debug incident advance --incident-dir checkout-incident --wait 10m
gregale debug incident advance --latest --wait 5m
gregale debug incident advance --latest --actionable
gregale debug incident advance --latest --actionable --dry-run
gregale debug incident advance --latest --app checkout --env staging --root ./incidents
gregale debug incident advance --incident-dir checkout-incident --after "$CHANGE_TIME" --wait 10m
gregale debug incident advance --incident-dir checkout-incident --follow-replacement "$DEPLOYMENT_ID" --wait 10m
gregale debug incident advance --incident-dir checkout-incident --follow-replacement "$DEPLOYMENT_ID" --wait 10m --save-on-failure
```

Choose --incident-dir DIR or --latest. With --actionable, selection uses saved next steps that are available now. Use --dry-run to preview the action and get a guarded command for the selected directory. Use --json for the selected incident directory, action taken, resulting state, and next action.

#### debug incident note

Record an investigation note in a saved incident

`gregale debug incident note <create>`

##### debug incident note create

Record an investigation note in a saved incident

`gregale debug incident note create --incident-dir <DIR> [--kind <KIND>] [--text <TEXT>] [--verification-sha256 <SHA256>] [--source <JSON>] [--for-follow-up <NOTE_ID>] [--completes <NOTE_ID>] [--from-result <RESULT_NOTE_ID>] [--reopens <COMPLETION_NOTE_ID>]`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | private directory containing the saved incident | required |
| `--kind <KIND>` | hypothesis, test_result, or next_step |  |
| `--text <TEXT>` | note text |  |
| `--verification-sha256 <SHA256>` | link a saved verification by SHA-256 |  |
| `--source <JSON>` | link a saved evidence source JSON object |  |
| `--for-follow-up <NOTE_ID>` | link a test result to this follow-up and keep the step open |  |
| `--completes <NOTE_ID>` | close the next-step note with this ID using a test result |  |
| `--from-result <RESULT_NOTE_ID>` | reuse a saved progress result and its evidence (requires --completes) |  |
| `--reopens <COMPLETION_NOTE_ID>` | reopen the follow-up closed by this completion note ID |  |

Examples:

```sh
gregale debug incident note create --incident-dir checkout-incident --kind next_step --text 'Check timeout errors on /checkout'
gregale debug incident note create --incident-dir checkout-incident --kind test_result --text 'Too few requests to confirm the timeout hypothesis' --for-follow-up "$NOTE_ID"
gregale debug incident note create --incident-dir checkout-incident --kind test_result --text 'Timeout errors returned to baseline' --completes "$NOTE_ID"
gregale debug incident note create --incident-dir checkout-incident --completes "$NOTE_ID" --from-result "$RESULT_NOTE_ID"
gregale debug incident note create --incident-dir checkout-incident --reopens "$COMPLETION_NOTE_ID" --text='Timeouts returned after the rollout'
```

Supply --kind and --text to write a note, or use --completes and --from-result to reuse saved progress. Use --reopens with --text to reopen the latest completion. Runs offline. Incident handoffs and exports include the notes and their saved evidence links.

### debug status

Read app health or show the next step for a saved incident

`gregale debug status [--app <SLUG>] [--env <ENV>] [--since <DURATION>] [--routes] [--incident-dir <DIR>] [--latest] [--root <DIR>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (same as the &lt;slug&gt; positional; defaults to linked context) |  |
| `--env <ENV>` | registered environment (also --environment) |  |
| `--since <DURATION>` | include historical debugger evidence in the default scope |  |
| `--routes` | show recurring 5xx by serving route |  |
| `--incident-dir <DIR>` | show the saved incident and its next action offline |  |
| `--latest` | show the newest saved incident for the app and environment offline |  |
| `--root <DIR>` | directory to search with --latest (defaults to the current directory) |  |

Examples:

```sh
gregale debug status
gregale debug status checkout-api --env staging --routes
gregale debug status --latest
gregale debug status --incident-dir checkout-incident
```

Use --latest with --app, --environment, or --root to select a saved incident. Use --incident-dir on its own to open a specific saved incident.

### debug start

Capture and save a debugging incident automatically

`gregale debug start [--app <SLUG>] [--env <ENV>] [--wait <DURATION>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (same as the &lt;slug&gt; positional; defaults to linked context) |  |
| `--env <ENV>` | registered environment for automatic capture (also --environment) |  |
| `--wait <DURATION>` | maximum time to wait for automatic capture evidence |  |

Examples:

```sh
gregale debug start
gregale debug start --app checkout --env staging
```

Creates a private incident directory in the current directory and shows the saved finding and next action.

### debug incidents

List saved incident directories offline

`gregale debug incidents [compare|export|import|merge|note] [--root <DIR>] [--app <SLUG>] [--env <ENV>] [--actionable] [--follow-ups] [--completed] [--activity] [--since <TIME>] [--until <RFC3339>] [--summary] [--export <DIR>]`

| Flag | Meaning | |
|---|---|---|
| `--root <DIR>` | directory to search (defaults to the current directory) |  |
| `--app <SLUG>` | filter by saved app slug |  |
| `--env <ENV>` | filter by saved environment (also --environment) |  |
| `--actionable` | show unresolved incidents that can be acted on now |  |
| `--follow-ups` | show open investigation follow-ups oldest first |  |
| `--completed` | show completed follow-ups newest first (requires --follow-ups) |  |
| `--activity` | show follow-up activity newest first (requires --follow-ups) |  |
| `--since <TIME>` | filter follow-up activity by duration or RFC3339 timestamp (requires --activity) |  |
| `--until <RFC3339>` | exclude activity at or after this RFC3339 timestamp (requires --activity) |  |
| `--summary` | show one row per changed follow-up (requires --activity) |  |
| `--export <DIR>` | write the summary and incident archives to a new directory (requires --summary) |  |

Examples:

```sh
gregale debug incidents --app checkout --env staging
gregale --json debug incidents --actionable --root ./incidents
gregale debug incidents --follow-ups --root ./incidents --env staging
gregale debug incidents --follow-ups --completed --env staging
gregale debug incidents --follow-ups --activity --since 24h --env staging
gregale debug incidents --follow-ups --activity --summary --since 24h --env staging
gregale debug incidents --follow-ups --activity --summary --since "$SHIFT_START" --until "$SHIFT_END"
gregale debug incidents --follow-ups --activity --summary --since "$SHIFT_START" --until "$SHIFT_END" --export ./shift-handoff
```

Searches the selected directory and its immediate subdirectories. Lists the newest saved status first. An actionable list shows the earliest retry time when incidents are waiting. Choose --actionable or --follow-ups to change the view. Add --completed to --follow-ups to see completed steps or --activity to see their activity across saved incidents. Add --summary to --activity for one row per changed follow-up. Use --until to fix the exclusive end of an activity window.

#### debug incidents compare

Compare local incidents with an archive or shift handoff offline

`gregale debug incidents compare [--archive <PATH>] [--package <DIR>] [--incident-dir <DIR>] [--root <DIR>]`

| Flag | Meaning | |
|---|---|---|
| `--archive <PATH>` | saved incident archive to compare |  |
| `--package <DIR>` | portable shift handoff directory to compare |  |
| `--incident-dir <DIR>` | existing private incident directory to compare |  |
| `--root <DIR>` | directory to search for an archive match (defaults to the current directory) |  |

Examples:

```sh
gregale debug incidents compare --archive checkout-updated.incident.json
gregale debug incidents compare --archive checkout-updated.incident.json --incident-dir checkout-incident
gregale debug incidents compare --package ./shift-handoff --root ./incidents
```

Choose --archive PATH or --package DIR. Matches the original capture in the current directory and its immediate subdirectories. Use --root to search elsewhere. Use --incident-dir with --archive to choose a directory explicitly. Package comparison shows a status, merge preview, and suggested next action for each archive where available.

#### debug incidents export

Package a saved incident and its verification history into one file

`gregale debug incidents export [--incident-dir <DIR>] [--latest] [--root <DIR>] [--app <SLUG>] [--env <ENV>] --output <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | private directory containing the saved incident |  |
| `--latest` | select the newest saved incident for the app and environment |  |
| `--root <DIR>` | directory to search with --latest (defaults to the current directory) |  |
| `--app <SLUG>` | app slug for --latest (defaults to linked context) |  |
| `--env <ENV>` | environment for --latest (also --environment) |  |
| `--output <PATH>` | write the incident archive to a new JSON file | required |

Examples:

```sh
gregale debug incidents export --latest --output checkout.incident.json
```

Runs offline. Choose --latest or --incident-dir. Includes the original bytes and fingerprints of saved incident artifacts.

#### debug incidents import

Restore an incident archive into a new private directory

`gregale debug incidents import <archive> --incident-dir <DIR>`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | restore the incident to a new private directory | required |

Examples:

```sh
gregale debug incidents import checkout.incident.json --incident-dir checkout-incident
```

Runs offline. Verifies artifact fingerprints and report associations before restoring the incident. Shows the saved incident status and next action after import.

#### debug incidents merge

Merge a baseline and verification reports into a saved incident

`gregale debug incidents merge <archive> --incident-dir <DIR> [--dry-run] [--expect-plan <SHA256>]`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | existing private incident directory to update | required |
| `--dry-run` | preview the merge without writing saved artifacts |  |
| `--expect-plan <SHA256>` | merge only if the reviewed plan fingerprint still matches |  |

Examples:

```sh
gregale debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident
gregale --json debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident --dry-run
gregale debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident --expect-plan "$PLAN_SHA256"
```

Runs offline. A pending incident can adopt a completed baseline when the original capture fingerprints match. New reports must match an exact capture fingerprint. A completed merge shows the saved incident status and next action. Conflicts and stale plans return exit 1. If --expect-plan is stale, the command returns the current preview without writing any artifacts.

#### debug incidents note

Record an investigation note in a saved incident

`gregale debug incidents note --incident-dir <DIR> [--kind <KIND>] [--text <TEXT>] [--verification-sha256 <SHA256>] [--source <JSON>] [--for-follow-up <NOTE_ID>] [--completes <NOTE_ID>] [--from-result <RESULT_NOTE_ID>] [--reopens <COMPLETION_NOTE_ID>]`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | private directory containing the saved incident | required |
| `--kind <KIND>` | hypothesis, test_result, or next_step |  |
| `--text <TEXT>` | note text |  |
| `--verification-sha256 <SHA256>` | link a saved verification by SHA-256 |  |
| `--source <JSON>` | link a saved evidence source JSON object |  |
| `--for-follow-up <NOTE_ID>` | link a test result to this follow-up and keep the step open |  |
| `--completes <NOTE_ID>` | close the next-step note with this ID using a test result |  |
| `--from-result <RESULT_NOTE_ID>` | reuse a saved progress result and its evidence (requires --completes) |  |
| `--reopens <COMPLETION_NOTE_ID>` | reopen the follow-up closed by this completion note ID |  |

Examples:

```sh
gregale debug incident note create --incident-dir checkout-incident --kind next_step --text 'Check timeout errors on /checkout'
gregale debug incident note create --incident-dir checkout-incident --kind test_result --text 'Too few requests to confirm the timeout hypothesis' --for-follow-up "$NOTE_ID"
gregale debug incident note create --incident-dir checkout-incident --kind test_result --text 'Timeout errors returned to baseline' --completes "$NOTE_ID"
gregale debug incident note create --incident-dir checkout-incident --completes "$NOTE_ID" --from-result "$RESULT_NOTE_ID"
gregale debug incident note create --incident-dir checkout-incident --reopens "$COMPLETION_NOTE_ID" --text='Timeouts returned after the rollout'
```

Supply --kind and --text to write a note, or use --completes and --from-result to reuse saved progress. Use --reopens with --text to reopen the latest completion. Runs offline. Incident handoffs and exports include the notes and their saved evidence links.

### debug dependencies

Show observed dependency latency and regressions

`gregale debug dependencies [--since <DURATION>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | lookback window |  |

### debug coverage

Show observed debugger signal coverage

`gregale debug coverage [--since <DURATION>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | lookback window |  |

Usage: coverage &lt;slug&gt; [--since D].

### debug running

Explain why an app is still running

`gregale debug running [--since <DURATION>] [--limit <N>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | lookback window |  |
| `--limit <N>` | maximum recent observations (1..100; default 20) |  |

Includes request evidence when available. Usage: running &lt;slug&gt; [--since D] [--limit N].

### debug regressions

List, watch, triage, or roll back regressions

`gregale debug regressions [watch|ack|acknowledge|dismiss|resolve|reopen|rollback] [--since <DURATION>] [--all] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | lookback window |  |
| `--all` | include every app in the account |  |

#### debug regressions watch

Watch regression changes (live stream by default)

`gregale debug regressions watch [--since <DURATION>] [--interval <DURATION>] [--all] [--poll] [--once] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--since <DURATION>` | lookback window |  |
| `--interval <DURATION>` | poll interval (250ms..1h) |  |
| `--all` | watch every app in the account |  |
| `--poll` | poll instead of using the live event stream |  |
| `--once` | poll once and exit |  |

#### debug regressions ack

Acknowledge a regression

`gregale debug regressions ack --release <UUID> --route <PATH> <slug>`

| Flag | Meaning | |
|---|---|---|
| `--release <UUID>` | regression deployment UUID (also --deployment-id) | required |
| `--route <PATH>` | regression route | required |

#### debug regressions acknowledge

Acknowledge a regression

`gregale debug regressions acknowledge --release <UUID> --route <PATH> <slug>`

| Flag | Meaning | |
|---|---|---|
| `--release <UUID>` | regression deployment UUID (also --deployment-id) | required |
| `--route <PATH>` | regression route | required |

#### debug regressions dismiss

Dismiss a regression

`gregale debug regressions dismiss --release <UUID> --route <PATH> [--dismissed-until <RFC3339>] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--release <UUID>` | regression deployment UUID (also --deployment-id) | required |
| `--route <PATH>` | regression route | required |
| `--dismissed-until <RFC3339>` | dismissal expiry (RFC3339; default 24h) |  |

#### debug regressions resolve

Resolve a regression

`gregale debug regressions resolve --release <UUID> --route <PATH> <slug>`

| Flag | Meaning | |
|---|---|---|
| `--release <UUID>` | regression deployment UUID (also --deployment-id) | required |
| `--route <PATH>` | regression route | required |

#### debug regressions reopen

Reopen a regression

`gregale debug regressions reopen --release <UUID> --route <PATH> <slug>`

| Flag | Meaning | |
|---|---|---|
| `--release <UUID>` | regression deployment UUID (also --deployment-id) | required |
| `--route <PATH>` | regression route | required |

#### debug regressions rollback

Roll back an app from the regressions view

`gregale debug regressions rollback [--to <ID>] --yes <slug>`

| Flag | Meaning | |
|---|---|---|
| `--to <ID>` | target superseded deployment ID |  |
| `--yes` | confirm the rollback | required |

### debug bundle

Export or review an incident bundle

`gregale debug bundle [--app <SLUG>] [--env <ENV>] [--since <DURATION>] [--route <ROUTE>] [--top-route] [--signal <SIGNAL>] [--startup-group <GROUP>] [--window-end <RFC3339>] [--serving-releases <IDS>] [--finding-environment-id <ID>] [--source <ID>] [--mirror <ID>] [--output <PATH>] [--report <PATH>] [--incident-dir <DIR>] [--wait <DURATION>] [--resume-capture] [<slug>] [<request-id-or-row-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug (same as the &lt;slug&gt; positional; defaults to linked context) |  |
| `--env <ENV>` | registered environment for scoped capture (also --environment) |  |
| `--since <DURATION>` | exact-request mode regression and comparison lookback |  |
| `--route <ROUTE>` | exact method and path for scoped capture, or a route filter for deployment comparison |  |
| `--top-route` | find and capture the top confirmed route for the selected signal |  |
| `--signal <SIGNAL>` | errors or latency for --route or --top-route, or auto for --top-route |  |
| `--startup-group <GROUP>` | startup group for route latency (warm or cold-start) |  |
| `--window-end <RFC3339>` | original closed route finding window end (requires --route and --serving-releases) |  |
| `--serving-releases <IDS>` | original route finding serving release IDs, comma-separated |  |
| `--finding-environment-id <ID>` | original named environment ID from route discovery |  |
| `--source <ID>` | source deployment ID (requires --mirror) |  |
| `--mirror <ID>` | comparison deployment ID (requires --source) |  |
| `--output <PATH>` | write bundle to PATH (default stdout; use - for stdout) |  |
| `--report <PATH>` | review a saved incident bundle offline |  |
| `--incident-dir <DIR>` | create the incident bundle in a private directory |  |
| `--wait <DURATION>` | maximum time to wait for automatic capture evidence |  |
| `--resume-capture` | resume a pending automatic capture in --incident-dir |  |

Examples:

```sh
gregale debug bundle --output incident.json
gregale debug bundle checkout-api --env staging --top-route --output incident.json
gregale debug bundle checkout-api --env staging --top-route --signal latency --output slowdown.json
gregale debug bundle checkout-api --env staging --route 'POST /checkout'
gregale debug bundle checkout-api --env staging --route 'POST /checkout' --signal latency --output slowdown.json
gregale debug bundle checkout-api --env staging --route 'POST /checkout' --signal latency --startup-group cold-start --output slowdown.json
gregale debug bundle checkout-api --env staging --top-route --signal latency --startup-group cold-start --output slowdown.json
gregale debug bundle --report incident.json
gregale debug bundle checkout --env staging --top-route --incident-dir checkout-incident
gregale debug bundle checkout --env staging --top-route --signal auto --incident-dir checkout-incident
gregale debug bundle checkout --env staging --top-route --signal auto --wait 5m --incident-dir checkout-incident
gregale debug bundle --incident-dir checkout-incident --resume-capture --wait 5m
```

### debug verify

Verify 5xx or latency recovery against a captured incident

`gregale debug verify [--from <PATH>] [--after <RFC3339>] [--release <ID>] [--rollback-operation <UUID>] [--startup-group <GROUP>] [--wait <DURATION>] [--output <PATH>] [--report <PATH>] [--against <PATH>] [--archive <PATH>] [--verification-sha256 <SHA256>] [--against-sha256 <SHA256>] [--resume <PATH>] [--save-next] [--incident-dir <DIR>] [--resume-latest] [--save-on-failure] [--for-follow-up <NOTE_ID>]`

| Flag | Meaning | |
|---|---|---|
| `--from <PATH>` | scoped incident bundle JSON file |  |
| `--after <RFC3339>` | recorded change completion time |  |
| `--release <ID>` | pin a deployment using its recorded rollout completion time with --after (also --deployment) |  |
| `--rollback-operation <UUID>` | exact rollback operation UUID (exclusive with --after) |  |
| `--startup-group <GROUP>` | latency verification target (warm or cold-start) |  |
| `--wait <DURATION>` | maximum time to wait for rollout or rollback completion and post-change evidence |  |
| `--output <PATH>` | save the final result to a new private JSON file |  |
| `--report <PATH>` | review a saved verification report offline |  |
| `--against <PATH>` | compare with another saved verification report (requires --report) |  |
| `--archive <PATH>` | review or compare saved checks in an exported incident archive |  |
| `--verification-sha256 <SHA256>` | SHA-256 of the saved check to review |  |
| `--against-sha256 <SHA256>` | SHA-256 of the previous saved check to compare |  |
| `--resume <PATH>` | resume an inconclusive report with the original --from bundle |  |
| `--save-next` | save the next check or retry time in a new private report beside --resume |  |
| `--incident-dir <DIR>` | verify the saved bundle and append a report in this directory |  |
| `--resume-latest` | resume the latest inconclusive report in --incident-dir |  |
| `--save-on-failure` | collect and save evidence after a failed replacement check in --incident-dir |  |
| `--for-follow-up <NOTE_ID>` | record verification as progress on an open follow-up in --incident-dir |  |

Examples:

```sh
gregale debug verify --from incident.json
gregale debug verify --from incident.json --wait 10m
gregale debug verify --from incident.json --rollback-operation OPERATION_ID --wait 10m
gregale debug verify --from slowdown.json --wait 10m
gregale debug verify --from slowdown.json --startup-group cold-start --wait 10m
gregale debug verify --from incident.json --wait 10m --output recovery.json
gregale debug verify --report recovery.json
gregale debug verify --report retry.json --against first-check.json
gregale debug verify --incident-dir checkout-incident --verification-sha256 "$CHECK_SHA"
gregale debug verify --archive checkout.incident.json --verification-sha256 "$CHECK_SHA" --against-sha256 "$PREVIOUS_SHA"
gregale debug verify --from incident.json --resume first-check.json --wait 10m --output retry.json
gregale debug verify --incident-dir checkout-incident --wait 10m
gregale debug verify --incident-dir checkout-incident --resume-latest --wait 10m
gregale debug verify --incident-dir checkout-incident --resume-latest --save-on-failure
gregale debug verify --incident-dir checkout-incident --for-follow-up "$NOTE_ID" --wait 10m
```

Use --from or --incident-dir to verify live. Use --verification-sha256 with --archive or --incident-dir to review a saved check offline. Add --against-sha256 to compare it with another saved check. Offline review and comparison return the selected check&#39;s verdict exit code.

### debug investigate

Open the evidence behind a saved investigation lead

`gregale debug investigate [--incident-dir <DIR>] [--verification-sha256 <SHA256>] [--against-sha256 <SHA256>] [--latest] [--root <DIR>] [--app <SLUG>] [--env <ENV>] [--offline] [--save] [--retry-missing]`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | private directory containing the saved incident |  |
| `--verification-sha256 <SHA256>` | select the verification with this exact SHA-256 (requires --incident-dir) |  |
| `--against-sha256 <SHA256>` | save a recovery diff against this failed check (requires --verification-sha256 and --save) |  |
| `--latest` | select the newest saved incident for the app and environment |  |
| `--root <DIR>` | directory to search with --latest (defaults to the current directory) |  |
| `--app <SLUG>` | app slug for --latest (defaults to linked context) |  |
| `--env <ENV>` | environment for --latest (also --environment) |  |
| `--offline` | show saved evidence without making API calls |  |
| `--save` | save evidence alongside the selected verification |  |
| `--retry-missing` | retry and save only missing evidence with a retryable read |  |

Examples:

```sh
gregale debug investigate --latest
gregale --json debug investigate --incident-dir checkout-incident
gregale debug investigate --latest --offline
gregale debug investigate --incident-dir checkout-incident --save
gregale debug investigate --incident-dir checkout-incident --retry-missing
gregale debug investigate --incident-dir checkout-incident --verification-sha256 "$CHECK_SHA" --save
gregale debug investigate --incident-dir checkout-incident --verification-sha256 "$RECOVERED_SHA" --against-sha256 "$FAILED_SHA" --save
```

Choose --incident-dir DIR or --latest. Use --json for the selected incident, saved lead, and evidence result.

### debug handoff

Review a saved incident or portable shift handoff

`gregale debug handoff [--from <PATH>] [--archive <PATH>] [--package <DIR>] [--follow-up <NOTE_ID>] [--until <RFC3339>] [--verification <PATH>]... [--incident-dir <DIR>] [--latest] [--root <DIR>] [--app <SLUG>] [--env <ENV>]`

| Flag | Meaning | |
|---|---|---|
| `--from <PATH>` | saved incident bundle JSON file |  |
| `--archive <PATH>` | review an exported incident archive directly |  |
| `--package <DIR>` | open a portable shift handoff and check its archives offline |  |
| `--follow-up <NOTE_ID>` | review a saved follow-up by its exact note ID |  |
| `--until <RFC3339>` | review a follow-up before this RFC3339 timestamp (requires --follow-up) |  |
| `--verification <PATH>` | saved verification report JSON file |  |
| `--incident-dir <DIR>` | private directory containing the saved incident |  |
| `--latest` | select the newest saved incident for the app and environment |  |
| `--root <DIR>` | directory to search with --latest (defaults to the current directory) |  |
| `--app <SLUG>` | app slug for --latest (defaults to linked context) |  |
| `--env <ENV>` | environment for --latest (also --environment) |  |

Examples:

```sh
gregale debug handoff --from incident.json --verification first-check.json --verification retry.json
gregale --json debug handoff --from incident.json --verification retry.json
gregale debug handoff --incident-dir checkout-incident
gregale debug handoff --latest
gregale debug handoff --archive checkout.incident.json
gregale debug handoff --package ./shift-handoff
gregale debug handoff --incident-dir checkout-incident --follow-up "$NOTE_ID"
gregale debug handoff --archive checkout.incident.json --follow-up "$NOTE_ID" --until "$SHIFT_END"
```

Runs offline. Use --package DIR on its own to check the archives in a portable shift handoff and open its summary. Archive issues return exit 1 while preserving valid rows. Use --follow-up with a saved incident directory or archive to review the exact step and its results. Add --until for a read-only historical follow-up review. The default output is Markdown. Use --json for the structured handoff or follow-up review.

### debug evidence

Open verified fields from saved incident evidence

`gregale debug evidence [--incident-dir <DIR>] [--archive <PATH>] [--source <JSON>] [--summary] [--verification-sha256 <SHA256>]`

| Flag | Meaning | |
|---|---|---|
| `--incident-dir <DIR>` | private directory containing the saved incident |  |
| `--archive <PATH>` | exported incident archive |  |
| `--source <JSON>` | source object from the evidence summary |  |
| `--summary` | open all sources from the latest saved failed replacement |  |
| `--verification-sha256 <SHA256>` | open the failed verification with this exact SHA-256 (requires --summary) |  |

Examples:

```sh
gregale debug evidence --incident-dir checkout-incident --source "$SOURCE"
gregale debug evidence --archive checkout.incident.json --source "$SOURCE"
gregale debug evidence --incident-dir checkout-incident --summary
gregale debug evidence --archive checkout.incident.json --summary --verification-sha256 "$CHECK_SHA"
```

Choose --incident-dir DIR or --archive PATH. Use --source to open one field or --summary to open the latest failed replacement&#39;s evidence. Summary output reports a value or error for each source and exits 1 when any item fails.


## insight

Count product events, funnels and retention, by flag variant

`gregale insight [<subcommand>]`

Events come from the Flags SDK&#39;s track(). Breakdowns take flag:KEY, property:KEY or profile:KEY; a unit&#39;s flag value is the one on its anchor event, else its earliest event that carries the flag.

With --unit subject, --by profile:KEY and --where profile.KEY:VALUE use each user&#39;s current profile.

### insight event

Count an event per day or hour

#### insight event list

Count an event per day or hour

`gregale insight event list [--project <slug>] [--env <slug>] [--from <TIME>] [--until <TIME>] [--unit <UNIT>] [--by <BREAKDOWN>] [--interval <INTERVAL>] [--where <KEY:VALUE>]... <event>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--from <TIME>` | RFC 3339 time or duration ago such as 14d (default 7 days, 28 for retention) |  |
| `--until <TIME>` | RFC 3339 time or duration ago (default now) |  |
| `--unit <UNIT>` | customer (default) or subject |  |
| `--by <BREAKDOWN>` | breakdown: flag:KEY, property:KEY or profile:KEY |  |
| `--interval <INTERVAL>` | day (default) or hour |  |
| `--where <KEY:VALUE>` | property filter KEY:VALUE (repeatable) |  |

### insight funnel

Count units that complete steps in order within a window

`gregale insight funnel [get] [--project <slug>] [--env <slug>] [--from <TIME>] [--until <TIME>] [--unit <UNIT>] [--by <BREAKDOWN>] [--window <DURATION>] <step> <step> [<step>...]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--from <TIME>` | RFC 3339 time or duration ago such as 14d (default 7 days, 28 for retention) |  |
| `--until <TIME>` | RFC 3339 time or duration ago (default now) |  |
| `--unit <UNIT>` | customer (default) or subject |  |
| `--by <BREAKDOWN>` | breakdown: flag:KEY, property:KEY or profile:KEY |  |
| `--window <DURATION>` | conversion window, 1h to 720h (default 168h) |  |

#### insight funnel get

Count units that complete steps in order within a window

`gregale insight funnel get [--project <slug>] [--env <slug>] [--from <TIME>] [--until <TIME>] [--unit <UNIT>] [--by <BREAKDOWN>] [--window <DURATION>] <step> <step> [<step>...]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--from <TIME>` | RFC 3339 time or duration ago such as 14d (default 7 days, 28 for retention) |  |
| `--until <TIME>` | RFC 3339 time or duration ago (default now) |  |
| `--unit <UNIT>` | customer (default) or subject |  |
| `--by <BREAKDOWN>` | breakdown: flag:KEY, property:KEY or profile:KEY |  |
| `--window <DURATION>` | conversion window, 1h to 720h (default 168h) |  |

### insight retention

Show how many units come back after their first start event

`gregale insight retention [get] [--project <slug>] [--env <slug>] [--from <TIME>] [--until <TIME>] [--unit <UNIT>] [--by <BREAKDOWN>] [--period <PERIOD>] [--periods <N>] <start-event> <return-event>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--from <TIME>` | RFC 3339 time or duration ago such as 14d (default 7 days, 28 for retention) |  |
| `--until <TIME>` | RFC 3339 time or duration ago (default now) |  |
| `--unit <UNIT>` | customer (default) or subject |  |
| `--by <BREAKDOWN>` | breakdown: flag:KEY, property:KEY or profile:KEY |  |
| `--period <PERIOD>` | day (default) or week |  |
| `--periods <N>` | periods after the cohort, 1 to 12 (default 7) |  |

#### insight retention get

Show how many units come back after their first start event

`gregale insight retention get [--project <slug>] [--env <slug>] [--from <TIME>] [--until <TIME>] [--unit <UNIT>] [--by <BREAKDOWN>] [--period <PERIOD>] [--periods <N>] <start-event> <return-event>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--from <TIME>` | RFC 3339 time or duration ago such as 14d (default 7 days, 28 for retention) |  |
| `--until <TIME>` | RFC 3339 time or duration ago (default now) |  |
| `--unit <UNIT>` | customer (default) or subject |  |
| `--by <BREAKDOWN>` | breakdown: flag:KEY, property:KEY or profile:KEY |  |
| `--period <PERIOD>` | day (default) or week |  |
| `--periods <N>` | periods after the cohort, 1 to 12 (default 7) |  |

### insight request

Show requests, server errors and p95 latency per value of a flag

#### insight request list

Show requests, server errors and p95 latency per value of a flag

`gregale insight request list [--project <slug>] [--env <slug>] --flag <KEY> [--from <TIME>] [--until <TIME>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--flag <KEY>` | the flag to split by | required |
| `--from <TIME>` | RFC 3339 time or duration ago such as 36h (default 1 day) |  |
| `--until <TIME>` | RFC 3339 time or duration ago (default now) |  |

### insight cohort

list · create · get · update · delete · refresh

#### insight cohort list

List the environment&#39;s cohorts and their member counts

`gregale insight cohort list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight cohort create

Save a cohort from an event, a missing event or a funnel

`gregale insight cohort create [--project <slug>] [--env <slug>] --kind <KIND> [--event <EVENT>] --days <N> [--min-count <N>] [--step <EVENT>]... [--window <DURATION>] [--where <KEY:VALUE>]... [--events] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | did, did_not or funnel | required |
| `--event <EVENT>` | the event (did, did_not) |  |
| `--days <N>` | look back this many days | required |
| `--min-count <N>` | did: at least this many events (default 1) |  |
| `--step <EVENT>` | funnel step event (repeatable, 2 to 6) |  |
| `--window <DURATION>` | funnel completion window, 1h to 720h |  |
| `--where <KEY:VALUE>` | event property filter KEY:VALUE (repeatable) |  |
| `--events` | publish gregale.analytics cohort.entered/cohort.left when members change |  |

Examples:

```sh
gregale insight cohort create power-buyers --kind did --event order_completed --min-count 3 --days 30 --project shop
```

#### insight cohort get

Show a cohort&#39;s definition, members and last refresh

`gregale insight cohort get [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight cohort update

Turn a cohort&#39;s membership events on or off

`gregale insight cohort update [--project <slug>] [--env <slug>] --events <value> <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--events <value>` | --events=true or --events=false (with the equals sign): publish cohort.entered/cohort.left on the event bus | required |

Examples:

```sh
gregale insight cohort update power-buyers --events=true --project shop
```

#### insight cohort delete

Delete a cohort; rules that target it stop matching

`gregale insight cohort delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight cohort refresh

Recompute a cohort&#39;s members now

`gregale insight cohort refresh [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### insight saved

Save analytics queries to run, export, digest and alert on

Anyone who can read the project lists and runs saved insights. Digests go out at 08:00 UTC (weekly on Mondays); alerts are checked every 15 minutes. 50 saved insights per environment, 5 channels each.

#### insight saved list

List the environment&#39;s saved insights, last values and schedules

`gregale insight saved list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight saved create

Save an events, funnel or retention query

`gregale insight saved create [--project <slug>] [--env <slug>] --kind <KIND> [--name <NAME>] [--days <N>] [--event <EVENT>] [--measure <MEASURE>] [--interval <INTERVAL>] [--where <KEY:VALUE>]... [--step <EVENT>]... [--window <DURATION>] [--start-event <EVENT>] [--return-event <EVENT>] [--period <PERIOD>] [--periods <N>] [--unit <UNIT>] [--by <BREAKDOWN>] [--digest <SCHEDULE>] [--alert <OP:THRESHOLD>] [--channel <ID>]... [--replace] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | events, funnel or retention | required |
| `--name <NAME>` | display name (default the key) |  |
| `--days <N>` | cover the last N days (default 7, 28 for retention) |  |
| `--event <EVENT>` | events: the event |  |
| `--measure <MEASURE>` | events: events (default) or value |  |
| `--interval <INTERVAL>` | events: day (default) or hour |  |
| `--where <KEY:VALUE>` | events: property filter KEY:VALUE (repeatable) |  |
| `--step <EVENT>` | funnel: step event (repeatable, 2 to 6) |  |
| `--window <DURATION>` | funnel: conversion window, 1h to 720h |  |
| `--start-event <EVENT>` | retention: the start event |  |
| `--return-event <EVENT>` | retention: the return event |  |
| `--period <PERIOD>` | retention: day (default) or week |  |
| `--periods <N>` | retention: periods after the cohort, 1 to 12 |  |
| `--unit <UNIT>` | customer (default) or subject |  |
| `--by <BREAKDOWN>` | breakdown: flag:KEY, property:KEY or profile:KEY |  |
| `--digest <SCHEDULE>` | send a daily or weekly digest |  |
| `--alert <OP:THRESHOLD>` | alert when the value crosses OP:THRESHOLD (gt, gte, lt, lte); funnel and retention values are fractions |  |
| `--channel <ID>` | notification channel ID for digests and alerts (repeatable) |  |
| `--replace` | replace the saved insight with this key |  |

Examples:

```sh
gregale insight saved create checkout-conv --kind funnel --step signup --step order_completed --days 14 --project shop
gregale insight saved create orders --kind events --event order_completed --digest weekly --alert lt:100 --channel CHANNEL_ID --project shop
```

#### insight saved get

Show a saved insight, its schedule and last scheduled run

`gregale insight saved get [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight saved run

Run a saved insight now, or export it as CSV

`gregale insight saved run [--project <slug>] [--env <slug>] [--format <FORMAT>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--format <FORMAT>` | table (default), json or csv |  |

#### insight saved delete

Delete a saved insight; its digests and alert stop

`gregale insight saved delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### insight key

list · create · delete

#### insight key list

List the environment&#39;s ingest keys and when each was last used

`gregale insight key list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight key create

Create a server or browser ingest key; the key is shown once

`gregale insight key create [--project <slug>] [--env <slug>] [--kind <KIND>] [--origin <ORIGIN>]... <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | server (default) or browser |  |
| `--origin <ORIGIN>` | browser: allowed page origin (repeatable, 1 to 10) |  |

Examples:

```sh
gregale insight key create backend
gregale insight key create shop --kind browser --origin https://shop.example
```

#### insight key delete

Revoke an ingest key; events sent with it are refused

`gregale insight key delete [--project <slug>] [--env <slug>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### insight setting

get · set

#### insight setting get

Show the environment&#39;s analytics settings

`gregale insight setting get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight setting set

Change the environment&#39;s analytics settings

`gregale insight setting set [--project <slug>] [--env <slug>] --request-events <on|off>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--request-events <on|off>` | on or off | required |

Examples:

```sh
gregale insight setting set --request-events on
```

### insight destination

list · create · delete

#### insight destination list

List export destinations, their progress and last error

`gregale insight destination list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight destination create

Create a bucket or webhook export destination

`gregale insight destination create [--project <slug>] [--env <slug>] --kind <KIND> [--url <URL>] [--endpoint <URL>] [--region <REGION>] [--bucket <NAME>] [--prefix <PREFIX>] [--access-key-id <ID>] [--secret-access-key-stdin] <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | bucket or webhook | required |
| `--url <URL>` | webhook: the https URL |  |
| `--endpoint <URL>` | bucket: the S3-compatible service URL |  |
| `--region <REGION>` | bucket: region (default auto) |  |
| `--bucket <NAME>` | bucket: bucket name |  |
| `--prefix <PREFIX>` | bucket: key prefix |  |
| `--access-key-id <ID>` | bucket: access key ID (default $AWS_ACCESS_KEY_ID) |  |
| `--secret-access-key-stdin` | bucket: read the secret access key from stdin (default $AWS_SECRET_ACCESS_KEY) |  |

Examples:

```sh
gregale insight destination create warehouse --kind bucket --endpoint https://s3.us-east-1.amazonaws.com --region us-east-1 --bucket acme-events --prefix gregale
gregale insight destination create stream --kind webhook --url https://hooks.example.com/gregale
```

#### insight destination delete

Delete an export destination; nothing more is sent to it

`gregale insight destination delete [--project <slug>] [--env <slug>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### insight cohorts

Save customer cohorts that flag rules can target

Rules target a cohort with --attr cohort=KEY. Members are recomputed hourly; Hobby 1,000 / Pro 10,000 / Scale 100,000 customers per cohort, 20 cohorts per environment.

#### insight cohorts list

List the environment&#39;s cohorts and their member counts

`gregale insight cohorts list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight cohorts create

Save a cohort from an event, a missing event or a funnel

`gregale insight cohorts create [--project <slug>] [--env <slug>] --kind <KIND> [--event <EVENT>] --days <N> [--min-count <N>] [--step <EVENT>]... [--window <DURATION>] [--where <KEY:VALUE>]... [--events] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | did, did_not or funnel | required |
| `--event <EVENT>` | the event (did, did_not) |  |
| `--days <N>` | look back this many days | required |
| `--min-count <N>` | did: at least this many events (default 1) |  |
| `--step <EVENT>` | funnel step event (repeatable, 2 to 6) |  |
| `--window <DURATION>` | funnel completion window, 1h to 720h |  |
| `--where <KEY:VALUE>` | event property filter KEY:VALUE (repeatable) |  |
| `--events` | publish gregale.analytics cohort.entered/cohort.left when members change |  |

Examples:

```sh
gregale insight cohort create power-buyers --kind did --event order_completed --min-count 3 --days 30 --project shop
```

#### insight cohorts get

Show a cohort&#39;s definition, members and last refresh

`gregale insight cohorts get [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight cohorts update

Turn a cohort&#39;s membership events on or off

`gregale insight cohorts update [--project <slug>] [--env <slug>] --events <value> <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--events <value>` | --events=true or --events=false (with the equals sign): publish cohort.entered/cohort.left on the event bus | required |

Examples:

```sh
gregale insight cohort update power-buyers --events=true --project shop
```

#### insight cohorts delete

Delete a cohort; rules that target it stop matching

`gregale insight cohorts delete [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight cohorts refresh

Recompute a cohort&#39;s members now

`gregale insight cohorts refresh [--project <slug>] [--env <slug>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### insight keys

Create ingest keys to send events from any backend or browser

A server key is secret and sends events from any backend to POST https://api.gregale.dev/v1/events. A browser key is publishable: it sends analytics events only, only from its allowed origins. 10 keys per environment; 20 batches a second per key.

#### insight keys list

List the environment&#39;s ingest keys and when each was last used

`gregale insight keys list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight keys create

Create a server or browser ingest key; the key is shown once

`gregale insight keys create [--project <slug>] [--env <slug>] [--kind <KIND>] [--origin <ORIGIN>]... <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | server (default) or browser |  |
| `--origin <ORIGIN>` | browser: allowed page origin (repeatable, 1 to 10) |  |

Examples:

```sh
gregale insight key create backend
gregale insight key create shop --kind browser --origin https://shop.example
```

#### insight keys delete

Revoke an ingest key; events sent with it are refused

`gregale insight keys delete [--project <slug>] [--env <slug>] <id>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

### insight settings

Turn automatic request events on or off

With request events on, each request your apps serve to a verified customer becomes a gregale.request event (route, method, status; latency as the value), up to 100 per telemetry row. Request events count toward the monthly event quota.

#### insight settings get

Show the environment&#39;s analytics settings

`gregale insight settings get [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight settings set

Change the environment&#39;s analytics settings

`gregale insight settings set [--project <slug>] [--env <slug>] --request-events <on|off>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--request-events <on|off>` | on or off | required |

Examples:

```sh
gregale insight setting set --request-events on
```

### insight export

Download the environment&#39;s raw events as NDJSON

`gregale insight export [--project <slug>] [--env <slug>] [--from <TIME>] [--until <TIME>] [--event <EVENT>] [--output <FILE>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--from <TIME>` | RFC 3339 start (default 7 days ago) |  |
| `--until <TIME>` | RFC 3339 end (default now) |  |
| `--event <EVENT>` | only this event |  |
| `--output <FILE>` | write to this file instead of stdout |  |

Examples:

```sh
gregale insight export --from 2026-12-01T00:00:00Z --output events.ndjson
```

Pages of 10,000 events are fetched until the range is done; one JSON object per line with id, name, at, customer_id, subject_hash, value, properties, flags and source. The range stays within the plan&#39;s analytics retention.

### insight destinations

Send events daily to a bucket or continuously to a webhook

A bucket gets each complete UTC day as gzipped NDJSON at PREFIX/environment=ENV/date=YYYY-MM-DD/events-N.ndjson.gz (100,000 events a file) after 00:15 UTC. A webhook gets new events every minute in signed batches of up to 500. Failed runs retry every 30 minutes. 5 destinations per environment.

#### insight destinations list

List export destinations, their progress and last error

`gregale insight destinations list [--project <slug>] [--env <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |

#### insight destinations create

Create a bucket or webhook export destination

`gregale insight destinations create [--project <slug>] [--env <slug>] --kind <KIND> [--url <URL>] [--endpoint <URL>] [--region <REGION>] [--bucket <NAME>] [--prefix <PREFIX>] [--access-key-id <ID>] [--secret-access-key-stdin] <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |
| `--kind <KIND>` | bucket or webhook | required |
| `--url <URL>` | webhook: the https URL |  |
| `--endpoint <URL>` | bucket: the S3-compatible service URL |  |
| `--region <REGION>` | bucket: region (default auto) |  |
| `--bucket <NAME>` | bucket: bucket name |  |
| `--prefix <PREFIX>` | bucket: key prefix |  |
| `--access-key-id <ID>` | bucket: access key ID (default $AWS_ACCESS_KEY_ID) |  |
| `--secret-access-key-stdin` | bucket: read the secret access key from stdin (default $AWS_SECRET_ACCESS_KEY) |  |

Examples:

```sh
gregale insight destination create warehouse --kind bucket --endpoint https://s3.us-east-1.amazonaws.com --region us-east-1 --bucket acme-events --prefix gregale
gregale insight destination create stream --kind webhook --url https://hooks.example.com/gregale
```

#### insight destinations delete

Delete an export destination; nothing more is sent to it

`gregale insight destinations delete [--project <slug>] [--env <slug>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--project <slug>` | project slug (default: the linked checkout&#39;s) |  |
| `--env <slug>` | named environment (default production) (also --environment) |  |


## audit

Search your account&#39;s audit log

`gregale audit [<subcommand>] [<id>]`

### audit list

List audit events

`gregale audit list [--kind-prefix <PREFIX>] [--app <SLUG>] [--app-id <UUID>] [--since <DURATION|RFC3339>] [--limit <N>] [--include-anonymous] [--verbose]`

| Flag | Meaning | |
|---|---|---|
| `--kind-prefix <PREFIX>` | filter by kind prefix |  |
| `--app <SLUG>` | filter by app slug |  |
| `--app-id <UUID>` | filter by app UUID |  |
| `--since <DURATION|RFC3339>` | lower bound: a duration such as 1h, or RFC3339 |  |
| `--limit <N>` | maximum rows (1..100; default 50) |  |
| `--include-anonymous` | include rows without a subject |  |
| `--verbose` | expand stateless advisory rows |  |

### audit get

Show one audit event

`gregale audit get <id>`


## alert

Manage alert rules, channels, incidents, SLOs and checks

`gregale alert [<subcommand>] [--app <slug>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug |  |

### alert maintenance

list · create · cancel

#### alert maintenance list

List maintenance windows including expired and cancelled history

`gregale alert maintenance list --app <SLUG> [--env <SCOPE>] [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |
| `--cursor <CURSOR>` | history cursor (also --before) |  |
| `--limit <N>` | page size 1–50 |  |

#### alert maintenance create

Silence MCP readiness notifications while still recording incidents

`gregale alert maintenance create --app <SLUG> [--env <SCOPE>] [--since <TIME>] [--until <TIME>] [--duration <DURATION>] --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | exact environment (default default) (also --scope) |  |
| `--since <TIME>` | RFC3339 start (default now) (also --start) |  |
| `--until <TIME>` | RFC3339 end; mutually exclusive with duration (also --end) |  |
| `--duration <DURATION>` | duration from start up to 720h |  |
| `--reason <TEXT>` | maintenance reason | required |

#### alert maintenance cancel

End a window and retain cancellation attribution

`gregale alert maintenance cancel --app <SLUG> --id <UUID> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--id <UUID>` | maintenance window | required |
| `--reason <TEXT>` | cancellation reason | required |

### alert pagerduty

get · set · disable · ack-sync

#### alert pagerduty get

Read masked PagerDuty settings

`gregale alert pagerduty get --app <SLUG> --rule <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |

#### alert pagerduty set

Use PagerDuty as primary for unattempted incidents

`gregale alert pagerduty set --app <SLUG> --rule <UUID> --expected-version <N> --key-env <ENV> [--region <us|eu>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--key-env <ENV>` | environment variable containing the integration key | required |
| `--region <us|eu>` | PagerDuty Events API region (default us) |  |

#### alert pagerduty disable

Restore webhook primary for unattempted incidents

`gregale alert pagerduty disable --app <SLUG> --rule <UUID> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |

#### alert pagerduty ack-sync

Sync signed PagerDuty acknowledgements into readiness reminders

`gregale alert pagerduty ack-sync <get|set|disable|events>`

##### alert pagerduty ack-sync get

Read masked webhook configuration

`gregale alert pagerduty ack-sync get --app <SLUG> --rule <UUID> [--destination <primary|fallback>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--destination <primary|fallback>` | native PagerDuty receiver |  |

##### alert pagerduty ack-sync set

Bind a service and webhook subscription signing secret

`gregale alert pagerduty ack-sync set --app <SLUG> --rule <UUID> --expected-version <N> [--destination <primary|fallback>] [--expected-pagerduty-version <N>] [--expected-fallback-version <N>] --service-id <ID> --secret-env <ENV> [--sync-unacknowledgements]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--destination <primary|fallback>` | native PagerDuty receiver; default primary |  |
| `--expected-pagerduty-version <N>` | current native primary version; required for primary |  |
| `--expected-fallback-version <N>` | current fallback version; required for fallback |  |
| `--service-id <ID>` | PagerDuty service ID | required |
| `--secret-env <ENV>` | environment variable containing the webhook signing secret | required |
| `--sync-unacknowledgements` | resume bounded reminders after matching provider unacknowledgements (opt-in) |  |

##### alert pagerduty ack-sync disable

Revoke webhook signing credentials immediately

`gregale alert pagerduty ack-sync disable --app <SLUG> --rule <UUID> --expected-version <N> [--destination <primary|fallback>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--destination <primary|fallback>` | native PagerDuty receiver; omission selects the original callback binding |  |

##### alert pagerduty ack-sync events

Page through durable provider acknowledgement receipts

`gregale alert pagerduty ack-sync events --app <SLUG> --rule <UUID> [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--cursor <CURSOR>` | opaque event cursor (also --before) |  |
| `--limit <N>` | page size 1–50 |  |

### alert secret

Rotate the alert&#39;s webhook secret

#### alert secret rotate

Rotate the alert&#39;s webhook secret

`gregale alert secret rotate [--app <slug>] [--from-stdin] <alert-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked app) |  |
| `--from-stdin` | read the replacement secret from stdin |  |

### alert channel

Manage where alerts are sent: Slack, PagerDuty or email

#### alert channel list

List channels with their last delivery

`gregale alert channel list`

#### alert channel create

Add a channel; Slack URLs and PagerDuty keys are read from stdin

`gregale alert channel create --name <NAME> --kind <KIND> [--secret-stdin] [--pagerduty-region <REGION>] [--email <EMAIL>]`

| Flag | Meaning | |
|---|---|---|
| `--name <NAME>` | channel name, unique per account | required |
| `--kind <KIND>` | destination type | required; one of `slack` · `pagerduty` · `email` |
| `--secret-stdin` | read the Slack webhook URL or PagerDuty routing key from stdin |  |
| `--pagerduty-region <REGION>` | PagerDuty service region | one of `us` · `eu` |
| `--email <EMAIL>` | your account email (kind email) |  |

#### alert channel update

Rename a channel or replace its destination; read from stdin

`gregale alert channel update [--name <NAME>] [--secret-stdin] [--pagerduty-region <REGION>] <channel-id>`

| Flag | Meaning | |
|---|---|---|
| `--name <NAME>` | new channel name, unique per account |  |
| `--secret-stdin` | read the new Slack webhook URL or PagerDuty routing key from stdin |  |
| `--pagerduty-region <REGION>` | PagerDuty service region of the new key | one of `us` · `eu` |

#### alert channel test

Send a marked test notification

`gregale alert channel test <channel-id>`

#### alert channel delete

Delete a channel

`gregale alert channel delete [--yes] <channel-id>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | delete without prompting on a terminal |  |

### alert list

List alert rules

`gregale alert list [--app <slug>] [--env <ENV>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked app) |  |
| `--env <ENV>` | project environment whose rules to list; omitted is production (also --environment) |  |

### alert create

Add an alert rule

`gregale alert create [--app <slug>] [--env <ENV>] --name <NAME> [--metric <METRIC>] [--comparison <OP>] [--threshold <N>] [--window-spec <WINDOW>] [--event-subscription-id <UUID>] [--edge-rule-id <ID>] [--mcp-readiness-scope <SCOPE>] [--failure-source <SOURCE>] [--job <NAME>] [--cron <CRON_ID>] [--channel <CHANNEL_ID>]... [--custom-metric <NAME>] [--metric-label <KEY=VALUE>]... [--log-query <FILTERS>] [--saved-search <NAME>] [--slo <SLO_ID>] [--synthetic-check <CHECK_ID>] [--webhook-url <URL>] [--action <ACTION>] [--post-deploy-rollback-window <duration>] [--webhook-secret-stdin] [--webhook-secret <VALUE>] [--notify-resolved]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked app) |  |
| `--env <ENV>` | project environment the rule watches; a stage watches its own requests, errors, latency, cold starts or failed invocations; omitted is production (also --environment) |  |
| `--name <NAME>` | rule name (3..120 chars) | required |
| `--metric <METRIC>` | metric (mcp_tasks_metrics_stale includes the min=0 observer heartbeat) | one of `mcp_protocol_error_rate_pct` · `mcp_protocol_execution_p95_ms` · `route_insights_detected` · `route_monitor_incidents` · `route_health_holds` · `ai_budget_alerts` · `negative_margin_customers` · `oom_kills` · `boot_failures` · `job_failures` · `cron_missed_runs` · `cache_memory_used_pct` · `cache_evicted_keys` · `cache_resets` · `event_recovery_notification_admission_overdue_jobs` · `event_recovery_notification_admission_dead_jobs` · `event_recovery_notification_admission_unknown_jobs` · `event_recovery_notification_admission_no_receivers_jobs` · `event_recovery_notification_execution_overdue_jobs` · `event_recovery_notification_execution_dead_jobs` · `event_recovery_notification_execution_unknown_jobs` · `event_recovery_notification_execution_no_receivers_jobs` · `event_retention_expiring_receipts` · `event_storage_utilization_pct` · `event_execution_dead_letters` · `event_execution_dead_letter_rate_per_second` · `event_handler_failure_pct` · `event_completion_latency_p95_seconds` · `event_recovery_stalled_jobs` · `event_recovery_expiring_jobs` · `event_recovery_execution_waiting_jobs` · `event_recovery_execution_prolonged_wait_jobs` · `event_recovery_execution_unknown_jobs` · `event_recovery_execution_retention_risk_jobs` · `event_recovery_capacity_wait_jobs` · `event_pending_recipients` · `event_oldest_pending_seconds` · `event_retry_rate_per_second` · `event_terminal_failure_pct` · `event_routing_latency_p95_seconds` · `event_paused_seconds` · `event_drain_rate_per_second` · `error_rate_pct` · `latency_p50_ms` · `latency_p95_ms` · `latency_p99_ms` · `cold_start_pct` · `request_count` · `failed_invocations` · `api_up` · `account_spend_eur` · `deployment_failed` · `cert_expiry_seconds` · `cert_issuance_failed` · `queue_depth` · `queue_backlog` · `queue_oldest_age_seconds` · `pre_auth_target_threshold` · `pre_auth_target_signal_gap_pct` · `pre_auth_pressure` · `edge_validation_failures` · `edge_rejections` · `edge_waf_detections` · `workflow_failures` · `workflow_schedule_quota_skips` · `workflow_pending_age_seconds` · `workflow_waiting_age_seconds` · `workflow_due_age_seconds` · `log_error_lines` · `log_warn_lines` · `edge_rule_hits` · `edge_rule_log_hits` · `edge_rule_activity` · `cache_refresh_wakes` · `new_error_fingerprint` · `cold_wake_rate_pct` · `daily_cost_cents` · `slo_burn_rate` · `slo_budget_burn` · `slo_budget_remaining_pct` · `synthetic_check_consecutive_failures` · `synthetic_check_latency_p95_ms` · `canary_stuck_step` · `safedeploy_audit_emit_failing` · `deployment_audit_gc_failing` · `canary_fleet_in_flight_high` · `mcp_tasks_oldest_age_seconds` · `mcp_tasks_metrics_stale` · `mcp_task_promotion_hold_age_seconds` · `mcp_policy_unconverged_gateways` · `mcp_policy_unverified` · `mcp_readiness_unhealthy` · `mcp_catalog_drift` · `mcp_catalog_monitor_unavailable` · `mcp_oauth_reauthorization_required` · `mcp_oauth_renewal_failed` · `mcp_oauth_retirement_expiring` · `mcp_oauth_issuance_unknown` · `custom_metric` · `log_search_matches` |
| `--comparison <OP>` | gt\|gte\|lt\|lte\|above_baseline\|below_baseline |  |
| `--threshold <N>` | threshold value |  |
| `--window-spec <WINDOW>` | 5m\|15m\|1h\|6h\|24h\|7d\|15d |  |
| `--event-subscription-id <UUID>` | Subscription UUID for event consumer metrics |  |
| `--edge-rule-id <ID>` | edge rule for edge_rule_hits / edge_rule_log_hits (empty = all rules) |  |
| `--mcp-readiness-scope <SCOPE>` | readiness environment; omitted means all environments (immutable) |  |
| `--failure-source <SOURCE>` | any\|cron\|queue\|delayed_task\|async_invoke\|inbound_webhook |  |
| `--job <NAME>` | with --metric job_failures: count only this job&#39;s runs |  |
| `--cron <CRON_ID>` | with --metric cron_missed_runs or --failure-source cron: watch only this cron (see gregale cron list) |  |
| `--channel <CHANNEL_ID>` | notification channel id (repeatable); with one, the webhook is optional |  |
| `--custom-metric <NAME>` | Pushed custom metric to watch; required with --metric custom_metric |  |
| `--metric-label <KEY=VALUE>` | with --custom-metric: watch the series with this label (repeatable) |  |
| `--log-query <FILTERS>` | Log search filters to count, e.g. level=error&amp;q=timeout; with --metric log_search_matches |  |
| `--saved-search <NAME>` | Copy a saved log search&#39;s filters; with --metric log_search_matches |  |
| `--slo <SLO_ID>` | SLO id for slo_budget_burn or slo_budget_remaining_pct |  |
| `--synthetic-check <CHECK_ID>` | synthetic check id for synthetic_check_* metrics |  |
| `--webhook-url <URL>` | http(s) webhook URL (https recommended: deliveries are signed, not encrypted); required unless --channel |  |
| `--action <ACTION>` | alert action | one of `webhook` · `rollback` · `demote` · `promote` |
| `--post-deploy-rollback-window <duration>` | completed-release rollback window (0 off; up to 1h) |  |
| `--webhook-secret-stdin` | read the webhook signing secret from stdin (this or --webhook-secret is required) |  |
| `--webhook-secret <VALUE>` | webhook signing secret (prefer --webhook-secret-stdin) |  |
| `--notify-resolved` | also send the webhook a signed alert.resolved event when the rule recovers |  |

Examples:

```sh
printf '%s\n' "$WEBHOOK_SECRET" | gregale alert create --app my-api --name p95-latency --metric latency_p95_ms --comparison gt --threshold 800 --window-spec 15m --webhook-url https://hooks.example.com/gregale --webhook-secret-stdin
printf '%s\n' "$WEBHOOK_SECRET" | gregale alert create --app mcp-worker --name mcp-oldest-task-age --metric mcp_tasks_oldest_age_seconds --comparison gt --threshold 300 --window-spec 5m --webhook-url https://hooks.example.com/gregale --webhook-secret-stdin
printf '%s\n' "$WEBHOOK_SECRET" | gregale alert create --app mcp-worker --name mcp-task-metrics-stale --metric mcp_tasks_metrics_stale --comparison gt --threshold 0 --window-spec 5m --webhook-url https://hooks.example.com/gregale --webhook-secret-stdin
```

### alert get

Show one alert rule and its last delivery

`gregale alert get [--app <slug>] <alert-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked app) |  |

### alert deliveries

List a rule&#39;s webhook deliveries, newest first

`gregale alert deliveries [--app <slug>] [--interactive] [--limit <N>] [--include-test] [<alert-id>]`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (linked app or picker in interactive mode) |  |
| `--interactive` | choose a rule and delivery options |  |
| `--limit <N>` | max deliveries (1..100, default 20) |  |
| `--include-test` | include test deliveries |  |

Examples:

```sh
gregale alert deliveries --app my-api --interactive
```

### alert update

Update one alert rule

`gregale alert update [--interactive] [--app <slug>] [--name <NAME>] [--enabled] [--metric <METRIC>] [--comparison <OP>] [--threshold <N>] [--window-spec <WINDOW>] [--cooldown-minutes <N>] [--webhook-url <URL>] [--action <ACTION>] [--post-deploy-rollback-window <duration>] [--webhook-secret-stdin] [--notify-resolved] [--job <NAME>] [--cron <CRON_ID>] [<alert-id>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a rule, edit current settings, and confirm changes |  |
| `--app <slug>` | app slug (linked app or picker in interactive mode) |  |
| `--name <NAME>` | rule name (3..120 chars) |  |
| `--enabled` | turn the rule on or off (--enabled=false pauses it) |  |
| `--metric <METRIC>` | metric | one of `mcp_protocol_error_rate_pct` · `mcp_protocol_execution_p95_ms` · `route_insights_detected` · `route_monitor_incidents` · `route_health_holds` · `ai_budget_alerts` · `negative_margin_customers` · `oom_kills` · `boot_failures` · `job_failures` · `cron_missed_runs` · `cache_memory_used_pct` · `cache_evicted_keys` · `cache_resets` · `event_recovery_notification_admission_overdue_jobs` · `event_recovery_notification_admission_dead_jobs` · `event_recovery_notification_admission_unknown_jobs` · `event_recovery_notification_admission_no_receivers_jobs` · `event_recovery_notification_execution_overdue_jobs` · `event_recovery_notification_execution_dead_jobs` · `event_recovery_notification_execution_unknown_jobs` · `event_recovery_notification_execution_no_receivers_jobs` · `event_retention_expiring_receipts` · `event_storage_utilization_pct` · `event_execution_dead_letters` · `event_execution_dead_letter_rate_per_second` · `event_handler_failure_pct` · `event_completion_latency_p95_seconds` · `event_recovery_stalled_jobs` · `event_recovery_expiring_jobs` · `event_recovery_execution_waiting_jobs` · `event_recovery_execution_prolonged_wait_jobs` · `event_recovery_execution_unknown_jobs` · `event_recovery_execution_retention_risk_jobs` · `event_recovery_capacity_wait_jobs` · `event_pending_recipients` · `event_oldest_pending_seconds` · `event_retry_rate_per_second` · `event_terminal_failure_pct` · `event_routing_latency_p95_seconds` · `event_paused_seconds` · `event_drain_rate_per_second` · `error_rate_pct` · `latency_p50_ms` · `latency_p95_ms` · `latency_p99_ms` · `cold_start_pct` · `request_count` · `failed_invocations` · `api_up` · `account_spend_eur` · `deployment_failed` · `cert_expiry_seconds` · `cert_issuance_failed` · `queue_depth` · `queue_backlog` · `queue_oldest_age_seconds` · `pre_auth_target_threshold` · `pre_auth_target_signal_gap_pct` · `pre_auth_pressure` · `edge_validation_failures` · `edge_rejections` · `edge_waf_detections` · `workflow_failures` · `workflow_schedule_quota_skips` · `workflow_pending_age_seconds` · `workflow_waiting_age_seconds` · `workflow_due_age_seconds` · `log_error_lines` · `log_warn_lines` · `edge_rule_hits` · `edge_rule_log_hits` · `edge_rule_activity` · `cache_refresh_wakes` · `new_error_fingerprint` · `cold_wake_rate_pct` · `daily_cost_cents` · `slo_burn_rate` · `slo_budget_burn` · `slo_budget_remaining_pct` · `synthetic_check_consecutive_failures` · `synthetic_check_latency_p95_ms` · `canary_stuck_step` · `safedeploy_audit_emit_failing` · `deployment_audit_gc_failing` · `canary_fleet_in_flight_high` · `mcp_tasks_oldest_age_seconds` · `mcp_tasks_metrics_stale` · `mcp_task_promotion_hold_age_seconds` · `mcp_policy_unconverged_gateways` · `mcp_policy_unverified` · `mcp_readiness_unhealthy` · `mcp_catalog_drift` · `mcp_catalog_monitor_unavailable` · `mcp_oauth_reauthorization_required` · `mcp_oauth_renewal_failed` · `mcp_oauth_retirement_expiring` · `mcp_oauth_issuance_unknown` · `custom_metric` · `log_search_matches` |
| `--comparison <OP>` | gt\|gte\|lt\|lte\|above_baseline\|below_baseline |  |
| `--threshold <N>` | threshold value |  |
| `--window-spec <WINDOW>` | 5m\|15m\|1h\|6h\|24h\|7d\|15d |  |
| `--cooldown-minutes <N>` | minutes between repeat notifications of one breach |  |
| `--webhook-url <URL>` | http(s) webhook URL |  |
| `--action <ACTION>` | alert action | one of `webhook` · `rollback` · `demote` · `promote` |
| `--post-deploy-rollback-window <duration>` | completed-release rollback window (0 off; up to 1h) |  |
| `--webhook-secret-stdin` | read the replacement webhook secret from stdin |  |
| `--notify-resolved` | send the webhook alert.resolved events (=false turns them off) |  |
| `--job <NAME>` | job_failures rule: count only this job&#39;s runs (--job= clears) |  |
| `--cron <CRON_ID>` | cron_missed_runs or cron failure rule: watch only this cron (--cron= clears) |  |

Examples:

```sh
gregale alert update --app my-api --interactive
```

### alert delete

Delete one alert rule

`gregale alert delete [--app <slug>] [--yes] <alert-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <slug>` | app slug (defaults to the linked app) |  |
| `--yes` | accepted for consistency; rm does not prompt |  |

### alert preset

Browse or enable catalog alert presets

#### alert preset list

List the global alert preset catalog

`gregale alert preset list`

#### alert preset enable

Create an app alert from a preset or choose one interactively

`gregale alert preset enable [--interactive] [--app <slug>] [--webhook-url <URL>] [--channel <CHANNEL_ID>]... [--webhook-secret-stdin] [--webhook-secret <VALUE>] [--action <ACTION>] [--cooldown-minutes <N>] [--enabled] [<preset-name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a preset, review its rule, and enter a hidden signing secret |  |
| `--app <slug>` | app slug (interactive mode can use linked app or picker) |  |
| `--webhook-url <URL>` | HTTPS webhook receiver URL (required unless interactive or --channel) |  |
| `--channel <CHANNEL_ID>` | notification channel id to deliver to (repeatable) |  |
| `--webhook-secret-stdin` | read the webhook signing secret from stdin |  |
| `--webhook-secret <VALUE>` | signing secret (prefer --webhook-secret-stdin) |  |
| `--action <ACTION>` | alert action (default webhook) | one of `webhook` · `rollback` · `demote` · `promote` |
| `--cooldown-minutes <N>` | cooldown override; 0 uses the preset default |  |
| `--enabled` | rule is enabled by default; --enabled=false disables it |  |

Examples:

```sh
gregale alert preset enable --app my-api --interactive
```


## mcp

Connect agents, host MCP servers, or call MCP tools

`gregale mcp [<subcommand>]`

### mcp connect

Add Gregale&#39;s hosted MCP server to your agents

`gregale mcp connect [--client <NAME>] [--project] [--toolsets <LIST>] [--headless] [--force] [--dry-run] [--yes] [--check] [--ci] [--repo <OWNER/NAME>] [--branch <NAME>] [--key] [--scopes <LIST>] [--approvals <LIST>]`

| Flag | Meaning | |
|---|---|---|
| `--client <NAME>` | claude-code, codex, cursor, vscode, windsurf, antigravity or claude-desktop; repeatable (default: every client found) |  |
| `--project` | write this project&#39;s .mcp.json instead of the user-wide config |  |
| `--toolsets <LIST>` | MCP toolsets to list, comma-separated (default core) |  |
| `--headless` | mint an agent key for an agent with no person at a browser |  |
| `--force` | replace an existing gregale entry that differs |  |
| `--dry-run` | show what would be written |  |
| `--yes` | connect every client found without asking |  |
| `--check` | only check why an agent does not see Gregale; changes nothing |  |
| `--ci` | set up an agent in GitHub Actions: a keyless agent connection and its workflow |  |
| `--repo <OWNER/NAME>` | GitHub repository for --ci (default: the current clone&#39;s) |  |
| `--branch <NAME>` | branch the keyless --ci workflow runs on (default: the repository&#39;s default branch) |  |
| `--key` | with --ci, store an agent key as the repository secret GREGALE_AGENT_KEY instead |  |
| `--scopes <LIST>` | agent key scopes for --ci (default: what --toolsets needs; agent,deploy:write for core) |  |
| `--approvals <LIST>` | kinds of action the --ci key needs approval for (default: the account&#39;s, billing only unless changed; all; none) |  |

Examples:

```sh
gregale mcp connect
gregale mcp connect --client codex --toolsets core,operate
gregale mcp connect --client claude-code --project
gregale mcp connect --headless --yes
gregale mcp connect --check
gregale mcp connect --ci --repo acme/api
gregale mcp connect --ci --repo acme/api --branch release
gregale mcp connect --headless --toolsets sandbox --yes
```

With no --client, connects the clients it finds on this machine, asking for each one in a terminal.

The agent signs in through your browser the first time it connects; nothing secret is written. --headless mints an agent key instead and the config reads it from GREGALE_AGENT_KEY. The key holds deploy:write, or only sandboxes:write when --toolsets is sandbox alone; --ci does the same unless --scopes names the scopes.

Claude Code is configured with claude mcp add; Codex&#39;s ~/.codex/config.toml gets only its [mcp_servers.gregale] table; Cursor, VS Code, Windsurf and Antigravity get a gregale entry in their JSON config, keeping everything else; Antigravity signs in only through the browser, so --headless skips it. Claude Desktop adds remote servers only in its settings, so connect prints those steps.

--check changes nothing: it checks the hosted endpoint, each client&#39;s gregale entry, this directory&#39;s .mcp.json, the agent key in GREGALE_AGENT_KEY, your connected agents and approval requests waiting for you, and names the fix for each problem. It exits 1 when a check fails.

--ci stores no key: it creates an agent connection that only .github/workflows/gregale-agent.yml on the branch (--branch, default the repository&#39;s default) may act as. Each run trades GitHub&#39;s OIDC token for a one-hour token; pull request runs are refused. --key stores an agent key as the GREGALE_AGENT_KEY secret instead. --force on a repository with that secret switches it to keyless, deleting the secret and revoking its key.

### mcp server

Scaffold, deploy and check the MCP servers you host

#### mcp server invocation

Run one journaled registered-tool invocation; arguments come on stdin

`gregale mcp server invocation <run>`

##### mcp server invocation run

Run one journaled registered-tool invocation; arguments come on stdin

`gregale mcp server invocation run --id <ID> [--token-env <ENV>] [--delegated]`

| Flag | Meaning | |
|---|---|---|
| `--id <ID>` | queued invocation UUID | required |
| `--token-env <ENV>` | named MCP_* application OAuth token |  |
| `--delegated` | use the current connection exact native invocation grant |  |

#### mcp server export

Emit remote MCP connection JSON without credentials

`gregale mcp server export [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |

Examples:

```sh
gregale mcp server export --app my-mcp --name my-mcp
```

#### mcp server approval

Show or choose the channels that get agent approval requests

`gregale mcp server approval <channels>`

##### mcp server approval channels

Show or choose the channels that get agent approval requests

`gregale mcp server approval channels [--set <NAME,NAME>] [--clear]`

| Flag | Meaning | |
|---|---|---|
| `--set <NAME,NAME>` | replace with these comma-separated notification channel names |  |
| `--clear` | remove every channel; requests go to email only |  |

Examples:

```sh
gregale mcp server approval channels
gregale mcp server approval channels --set ops-slack
gregale mcp server approval channels --clear
```

These notification channels also get your agents&#39; approval requests. Without flags, shows them. Each request still emails the person who connected the agent.

Changing them needs an admin credential; an agent key cannot.

#### mcp server monitor

Manage reviewed catalog roles and OAuth connections

`gregale mcp server monitor <check|setup|disable|status|run|pause|resume|restart|stop|connect|reconnect|disconnect>`

##### mcp server monitor check

provider-check catalog observer

`gregale mcp server monitor check [--app <VALUE>] [--role <VALUE>] [--callback-port <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | managed OAuth role |  |
| `--callback-port <VALUE>` | override a dynamic loopback callback port (0–65535) |  |
| `--timeout <VALUE>` | browser authorization deadline |  |

##### mcp server monitor setup

setup catalog observer

`gregale mcp server monitor setup [--env <VALUE>] [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--env <VALUE>` | connection environment (default when omitted) (also --scope) |  |
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor disable

disable catalog observer

`gregale mcp server monitor disable [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor status

status catalog observer

`gregale mcp server monitor status [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor run

run catalog observer

`gregale mcp server monitor run [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor pause

pause catalog observer

`gregale mcp server monitor pause [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor resume

resume catalog observer

`gregale mcp server monitor resume [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor restart

restart catalog observer

`gregale mcp server monitor restart [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor stop

stop catalog observer

`gregale mcp server monitor stop [--app <VALUE>] [--role <VALUE>] [--all-roles] [--oauth-revocation-endpoint <VALUE>] [--oauth-revocation-auth-method <VALUE>] [--oauth-profile <VALUE>] [--oauth-token-auth-method <VALUE>] [--oauth-browser-redirect-uri <VALUE>] [--oauth-callback-port <VALUE>] [--oauth-resource <VALUE>] [--oauth-issuer <VALUE>] [--oauth-discovery-url <VALUE>] [--oauth-guided] [--oauth-authorization-endpoint <VALUE>] [--oauth-scopes <VALUE>] [--oauth-token-endpoint <VALUE>] [--oauth-client-id <VALUE>] [--oauth-refresh-secret-ref <VALUE>] [--oauth-client-secret-ref <VALUE>] [--managed] [--secret-ref <VALUE>] [--baseline <VALUE>] [--freshness-seconds <VALUE>] [--token-env <VALUE>] [--endpoint <VALUE>] [--interval <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | reviewed MCP authorization role |  |
| `--all-roles` | aggregate all configured roles (status only) |  |
| `--oauth-revocation-endpoint <VALUE>` | explicit HTTPS RFC 7009 endpoint |  |
| `--oauth-revocation-auth-method <VALUE>` | revocation authentication: none, client_secret_basic or client_secret_post |  |
| `--oauth-profile <VALUE>` | provider profile: generic (default), google or oidc |  |
| `--oauth-token-auth-method <VALUE>` | none, client_secret_basic or client_secret_post |  |
| `--oauth-browser-redirect-uri <VALUE>` | registered HTTPS console MCP callback URL |  |
| `--oauth-callback-port <VALUE>` | fixed loopback port; 0 chooses a dynamic port |  |
| `--oauth-resource <VALUE>` | reviewed HTTPS MCP resource indicator |  |
| `--oauth-issuer <VALUE>` | reviewed HTTPS provider issuer |  |
| `--oauth-discovery-url <VALUE>` | explicit HTTPS provider metadata URL |  |
| `--oauth-guided` | use browser authorization instead of a refresh secret |  |
| `--oauth-authorization-endpoint <VALUE>` | explicit HTTPS browser authorization endpoint |  |
| `--oauth-scopes <VALUE>` | space-separated OAuth scopes |  |
| `--oauth-token-endpoint <VALUE>` | explicit HTTPS OAuth token endpoint (managed setup) |  |
| `--oauth-client-id <VALUE>` | OAuth client ID (managed setup) |  |
| `--oauth-refresh-secret-ref <VALUE>` | app secret holding initial OAuth refresh token |  |
| `--oauth-client-secret-ref <VALUE>` | optional app secret for confidential client authentication |  |
| `--managed` | run a platform-managed observer (setup only) |  |
| `--secret-ref <VALUE>` | app environment secret:NAME for the managed MCP token (setup only) |  |
| `--baseline <VALUE>` | reviewed format-2 catalog baseline (setup only) |  |
| `--freshness-seconds <VALUE>` | maximum observation age (setup only) |  |
| `--token-env <VALUE>` | MCP client token environment variable name (setup/run) |  |
| `--endpoint <VALUE>` | MCP endpoint path (managed setup/run) |  |
| `--interval <VALUE>` | catalog check interval (managed setup/run) |  |
| `--timeout <VALUE>` | per-check read and report deadline |  |

##### mcp server monitor connect

connect catalog observer

`gregale mcp server monitor connect [--app <VALUE>] [--role <VALUE>] [--callback-port <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | managed OAuth role |  |
| `--callback-port <VALUE>` | override a dynamic loopback callback port (0–65535) |  |
| `--timeout <VALUE>` | browser authorization deadline |  |

##### mcp server monitor reconnect

reconnect catalog observer

`gregale mcp server monitor reconnect [--app <VALUE>] [--role <VALUE>] [--callback-port <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | managed OAuth role |  |
| `--callback-port <VALUE>` | override a dynamic loopback callback port (0–65535) |  |
| `--timeout <VALUE>` | browser authorization deadline |  |

##### mcp server monitor disconnect

disconnect catalog observer

`gregale mcp server monitor disconnect [--app <VALUE>] [--role <VALUE>] [--callback-port <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <VALUE>` | HTTP MCP app slug |  |
| `--role <VALUE>` | managed OAuth role |  |
| `--callback-port <VALUE>` | override a dynamic loopback callback port (0–65535) |  |
| `--timeout <VALUE>` | browser authorization deadline |  |

#### mcp server retirements

Inspect and recover durable OAuth grant retirement

`gregale mcp server retirements <ack|list|retry>`

##### mcp server retirements ack

Acknowledge manual provider cleanup

`gregale mcp server retirements ack --id <ID> [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--id <ID>` | retirement UUID | required |
| `--timeout <DURATION>` | API deadline |  |

##### mcp server retirements list

List retirement history

`gregale mcp server retirements list [--offset <N>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--offset <N>` | history page offset |  |
| `--timeout <DURATION>` | API deadline |  |

##### mcp server retirements retry

Retry provider retirement

`gregale mcp server retirements retry --id <ID> [--allow-active-grant-revocation] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--id <ID>` | retirement UUID | required |
| `--allow-active-grant-revocation` | allow active grant revocation |  |
| `--timeout <DURATION>` | API deadline |  |

#### mcp server tasks

Configure, release and inspect durable task workers

`gregale mcp server tasks <deploy|review|run|audit|bind|rehearse|configure|setup|status>`

##### mcp server tasks deploy

Review, deploy and resume a gated web and worker release

`gregale mcp server tasks deploy [--resume] --plan <PATH> [--state <PATH>] [plan|run|status|recover|restore|quarantine|retire]`

| Flag | Meaning | |
|---|---|---|
| `--resume` | resume a healthy failed rollout (recover only) |  |
| `--plan <PATH>` | native deployment plan JSON | required |
| `--state <PATH>` | persistent release journal outside source directories; required except for plan |  |

Examples:

```sh
gregale mcp server tasks deploy plan --plan release.json --json
gregale mcp server tasks deploy --plan release.json --state ./release-state.json
gregale mcp server tasks deploy status --plan release.json --state ./release-state.json
```

plan performs offline source review without --state; all other actions require --state. Review does not run migrations, execute Task code or certify deployed bindings.

##### mcp server tasks review

Prepare, inspect or decide on a durable Task stack review

`gregale mcp server tasks review [--plan <PATH>] [--id <ID>] [--reason <TEXT>] [--intent-sha256 <SHA256>] <prepare|get|approve|reject|revoke>`

| Flag | Meaning | |
|---|---|---|
| `--plan <PATH>` | local native plan required by prepare/get/approve |  |
| `--id <ID>` | stable intent ID; generated on prepare if omitted |  |
| `--reason <TEXT>` | reviewable purpose required by prepare |  |
| `--intent-sha256 <SHA256>` | exact digest required by owner decisions |  |

Examples:

```sh
gregale mcp server tasks review prepare --plan release.json --reason 'Review reports worker upgrade'
gregale mcp server tasks review get --id INTENT --plan release.json
gregale mcp server tasks review approve --id INTENT --plan release.json --intent-sha256 DIGEST
```

Records the owner decision on the pinned review. Approval covers the pinned review only and grants no execution authority. Prepare, get and approve re-review --plan; get invalidates observed drift. Reject/revoke use the retained review and need no source files.

##### mcp server tasks run

Authorize, inspect or plan recovery for a guarded Task release

`gregale mcp server tasks run --id <ID> [--operation-id <ID>] [--handover-id <ID>] [--qualification-sha256 <SHA256>] [--allow-local-checks] [--plan <PATH>] [--bindings-file <PATH>] [--intent-sha256 <SHA256>] [--allow-tool-execution] <authorize|apply|get|guard|inspect|plan-recovery|retire-qualify|retire-approve|retire-revoke|retire>`

| Flag | Meaning | |
|---|---|---|
| `--id <ID>` | exact reviewed intent identity | required |
| `--operation-id <ID>` | immutable owner-selected execution identity |  |
| `--handover-id <ID>` | settled recovery identity for retirement |  |
| `--qualification-sha256 <SHA256>` | separate retirement qualification digest |  |
| `--allow-local-checks` | allow reviewed local checks for retire-qualify |  |
| `--plan <PATH>` | owner-reviewed plan, authorize only |  |
| `--bindings-file <PATH>` | private owner binding JSON, authorize only |  |
| `--intent-sha256 <SHA256>` | owner-reviewed digest, authorize only |  |
| `--allow-tool-execution` | explicit consent to reviewed code, migrations and release effects |  |

Execution authority is separate from review approval. Only the requesting key can apply. Inspect and plan-recovery use native GET APIs and require no local files or bindings. Recovery plans include lifecycle progress and the next step, never grant execution, and never resume fenced executors or repeat committed recovery work. Retirement requires retained restore/quarantine results, separate owner qualification/approval and execution consent. Pending retirement only reconciles shutdown.

##### mcp server tasks audit

Inspect or decide on retained hosted Task source

`gregale mcp server tasks audit --id <ID> [--review-sha256 <SHA256>] [--intent-sha256 <SHA256>] <get|check|approve|reject|revoke>`

| Flag | Meaning | |
|---|---|---|
| `--id <ID>` | retained hosted source review identity | required |
| `--review-sha256 <SHA256>` | exact review fingerprint for checks and decisions |  |
| `--intent-sha256 <SHA256>` | exact intent digest for owner decisions |  |

Examples:

```sh
gregale mcp server tasks audit get --id INTENT
gregale mcp server tasks audit approve --id INTENT --intent-sha256 DIGEST --review-sha256 REVIEW
```

Source is retained for the original fifteen-minute deadline. Review metadata is readable by its requester and owner; decisions require an unscoped personal owner. Approval binds the exact source review and grants no credential or execution authority. Checks permanently invalidate observed drift.

##### mcp server tasks bind

Qualify or inspect hosted Task bindings

`gregale mcp server tasks bind [--id <INTENT>] [--intent-sha256 <DIGEST>] [--review-sha256 <DIGEST>] [--namespace <NAMESPACE>] [--web-database-ref <REF>] [--worker-database-ref <REF>] [--migration-database-ref <REF>] [--observer-database-ref <REF>] [--binding-sha256 <DIGEST>] <qualify|get|revoke>`

| Flag | Meaning | |
|---|---|---|
| `--id <INTENT>` | Retained source intent identity |  |
| `--intent-sha256 <DIGEST>` | Exact approved intent digest |  |
| `--review-sha256 <DIGEST>` | Exact approved review digest |  |
| `--namespace <NAMESPACE>` | Task queue namespace |  |
| `--web-database-ref <REF>` | Web native managed PostgreSQL reference |  |
| `--worker-database-ref <REF>` | Worker native managed PostgreSQL reference |  |
| `--migration-database-ref <REF>` | Worker migration-only reference |  |
| `--observer-database-ref <REF>` | Observer read-only reference |  |
| `--binding-sha256 <DIGEST>` | Exact binding fingerprint for revocation |  |

Examples:

```sh
gregale mcp server tasks bind get --id INTENT
gregale mcp server tasks bind revoke --id INTENT --binding-sha256 DIGEST
```

Owner-selected native managed PostgreSQL references only. Qualification runs bounded read-only catalog probes once per source intent; evidence expires within one minute or on drift. Credentials remain private and execution requires separate owner authorization.

##### mcp server tasks rehearse

Plan or approve an isolated hosted Task rehearsal

`gregale mcp server tasks rehearse --id <INTENT> [--intent-sha256 <DIGEST>] [--review-sha256 <DIGEST>] [--binding-sha256 <DIGEST>] [--plan-sha256 <DIGEST>] <plan|get|approve|revoke>`

| Flag | Meaning | |
|---|---|---|
| `--id <INTENT>` | Retained source intent identity | required |
| `--intent-sha256 <DIGEST>` | Exact retained intent digest for plan |  |
| `--review-sha256 <DIGEST>` | Exact approved review digest for plan |  |
| `--binding-sha256 <DIGEST>` | Exact passing binding digest for plan |  |
| `--plan-sha256 <DIGEST>` | Exact rehearsal plan digest for a decision |  |

An unscoped personal administrator API key is required. A plan reserves a disposable target identity and expires with the passing binding evidence. Approval records one decision and creates no runtime resources.

##### mcp server tasks configure

Preview or apply non-secret role settings before first deployment

`gregale mcp server tasks configure --app <SLUG> --role <ROLE> --namespace <NAME> [--worker-app <SLUG>] [--apply]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | reserved task app slug | required |
| `--role <ROLE>` | task process role | required; one of `web` · `worker` · `observer` |
| `--namespace <NAME>` | shared stable queue namespace | required |
| `--worker-app <SLUG>` | metrics destination for worker or observer |  |
| `--apply` | write the previewed non-secret settings |  |

Examples:

```sh
gregale mcp server tasks configure --app reports-worker --role worker --namespace reports --worker-app reports-worker
gregale mcp server tasks configure --app reports-observer --role observer --namespace reports --worker-app reports-worker --apply
```

##### mcp server tasks setup

Preview or apply the task-backlog scaling policy

`gregale mcp server tasks setup [--app <SLUG>] [--min <N>] [--max <N>] [--target <N>] [--observer-app <SLUG>] [--apply]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | worker app slug (defaults to the linked project app) |  |
| `--min <N>` | minimum replicas (default 1; use 0 with an always-on observer) |  |
| `--max <N>` | maximum replicas (default 10) |  |
| `--target <N>` | outstanding tasks per worker (default 4) |  |
| `--observer-app <SLUG>` | separate always-on observer publishing worker metrics |  |
| `--apply` | apply the proposed worker scaling policy |  |

Examples:

```sh
gregale mcp server tasks setup --app mcp-worker
gregale mcp server tasks setup --app mcp-worker --observer-app mcp-observer --min 0 --apply
```

##### mcp server tasks status

Show task scaling policy and custom metric freshness

`gregale mcp server tasks status [--app <SLUG>] [--details] [--require-fresh] [--max-oldest-age <DURATION>] [--max-without-compatible-worker <N>] [--sustain-for <DURATION>] [--poll-interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | worker app slug (defaults to the linked project app) |  |
| `--details` | include observer handler-version compatibility details |  |
| `--require-fresh` | fail when required metrics or observer signals are unavailable |  |
| `--max-oldest-age <DURATION>` | maximum oldest queued Task age |  |
| `--max-without-compatible-worker <N>` | maximum pending Tasks without compatible workers |  |
| `--sustain-for <DURATION>` | require a violation to persist before failing |  |
| `--poll-interval <DURATION>` | poll interval for sustained checks (default 15s) |  |

Examples:

```sh
gregale mcp server tasks status --app mcp-worker --json
```

#### mcp server team

Share one subscription with your team

`gregale mcp server team <handoff|list|invite|delete|usage|update>`

Members share the plan&#39;s usage; the plan sets how many seats a team has. Owner and admins invite, remove and cap members; a member may leave.

Removing a member revokes their keys at once. list prints a one-hour link to the hosted team page for owner and admins.

##### mcp server team handoff

Make another active member the owner (owner only)

`gregale mcp server team handoff --app <SLUG> [--timeout <DURATION>] <member-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--timeout <DURATION>` | API deadline (default 30s) |  |

##### mcp server team list

List members and seats

`gregale mcp server team list --app <SLUG> [--all] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--all` | include removed members |  |
| `--timeout <DURATION>` | API deadline (default 30s) |  |

##### mcp server team invite

Invite an address; prints the join link

`gregale mcp server team invite --app <SLUG> [--role <ROLE>] [--timeout <DURATION>] <email>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--role <ROLE>` | admin or member (default member) | one of `admin` · `member` |
| `--timeout <DURATION>` | API deadline (default 30s) |  |

Examples:

```sh
GREGALE_CONSUMER_KEY=ck_... gregale mcp server team invite --app my-mcp ada@example.com --role admin
```

##### mcp server team delete

Remove a member or cancel an invite; revokes their keys

`gregale mcp server team delete --app <SLUG> [--timeout <DURATION>] <member-id>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--timeout <DURATION>` | API deadline (default 30s) |  |

##### mcp server team usage

Show each member&#39;s share of the pool

`gregale mcp server team usage --app <SLUG> [--months <N>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--months <N>` | whole UTC months, the current one included (default 1, max 12) |  |
| `--timeout <DURATION>` | API deadline (default 30s) |  |

##### mcp server team update

Make a member an admin or a member

`gregale mcp server team update --role <ROLE> --cap <CAP> <member-id> <admin|member>`

| Flag | Meaning | |
|---|---|---|
| `--role <ROLE>` | admin or member (with it: --app, --timeout) | required |
| `--cap <CAP>` | units per month inside the shared pool (0 for none) (with it: --app, --timeout) | required |

#### mcp server approvals

get · set

`gregale mcp server approvals <get|set>`

##### mcp server approvals get

Show or choose the channels that get agent approval requests

`gregale mcp server approvals get [--set <NAME,NAME>] [--clear]`

| Flag | Meaning | |
|---|---|---|
| `--set <NAME,NAME>` | replace with these comma-separated notification channel names |  |
| `--clear` | remove every channel; requests go to email only |  |

Examples:

```sh
gregale mcp server approval channels
gregale mcp server approval channels --set ops-slack
gregale mcp server approval channels --clear
```

These notification channels also get your agents&#39; approval requests. Without flags, shows them. Each request still emails the person who connected the agent.

Changing them needs an admin credential; an agent key cannot.

##### mcp server approvals set

Show or choose the channels that get agent approval requests

`gregale mcp server approvals set [--set <NAME,NAME>] [--clear]`

| Flag | Meaning | |
|---|---|---|
| `--set <NAME,NAME>` | replace with these comma-separated notification channel names |  |
| `--clear` | remove every channel; requests go to email only |  |

Examples:

```sh
gregale mcp server approval channels
gregale mcp server approval channels --set ops-slack
gregale mcp server approval channels --clear
```

These notification channels also get your agents&#39; approval requests. Without flags, shows them. Each request still emails the person who connected the agent.

Changing them needs an admin credential; an agent key cannot.

#### mcp server tool-connection

Manage owner-approved execution OAuth connections

`gregale mcp server tool-connection <create|connect|reconnect|get|list|revoke>`

##### mcp server tool-connection create

Create an immutable execution connection from reviewed provider config

`gregale mcp server tool-connection create --id <UUID> --config <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | caller-retained connection UUID | required |
| `--config <PATH>` | owner-reviewed execution OAuth JSON configuration | required |

##### mcp server tool-connection connect

Authorize a new guided execution connection through browser PKCE

`gregale mcp server tool-connection connect --id <UUID> [--callback-port <PORT>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | exact new guided connection UUID | required |
| `--callback-port <PORT>` | IPv4 loopback callback port; 0 chooses a dynamic port |  |
| `--timeout <DURATION>` | browser authorization deadline, at most 5m |  |

##### mcp server tool-connection reconnect

Replace a guided connection with a new identity and new authorization

`gregale mcp server tool-connection reconnect --id <UUID> --from <UUID> [--callback-port <PORT>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | exact new guided connection UUID | required |
| `--from <UUID>` | old guided connection to replace and locally revoke | required |
| `--callback-port <PORT>` | IPv4 loopback callback port; 0 chooses a dynamic port |  |
| `--timeout <DURATION>` | browser authorization deadline, at most 5m |  |

##### mcp server tool-connection get

Read execution connection state without credentials

`gregale mcp server tool-connection get --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | exact connection UUID | required |

##### mcp server tool-connection list

List retained execution connections

`gregale mcp server tool-connection list [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--cursor <CURSOR>` | opaque continuation |  |
| `--limit <N>` | page size 1-20 |  |

##### mcp server tool-connection revoke

Revoke execution authority without deleting its identity

`gregale mcp server tool-connection revoke --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | exact connection UUID | required |

#### mcp server tool-publication

Review private candidate test authority and publication receipts

`gregale mcp server tool-publication <get|approve|revoke>`

##### mcp server tool-publication get

Inspect publication and candidate test approval metadata

`gregale mcp server tool-publication get --id <SHA256>`

| Flag | Meaning | |
|---|---|---|
| `--id <SHA256>` | exact publication identity | required |

##### mcp server tool-publication approve

Approve candidate tests with a sealed token or an OAuth connection

`gregale mcp server tool-publication approve --id <SHA256> --request-sha256 <SHA256> [--credential-secret-ref <REF>] [--credential-connection-id <UUID>] [--approve-readiness-roles]`

| Flag | Meaning | |
|---|---|---|
| `--id <SHA256>` | exact publication identity | required |
| `--request-sha256 <SHA256>` | reviewed candidate test request digest | required |
| `--credential-secret-ref <REF>` | owner-selected secret:MCP_* test token reference; exclusive with connection |  |
| `--credential-connection-id <UUID>` | owner-approved execution OAuth connection UUID; exclusive with secret reference |  |
| `--approve-readiness-roles` | approve candidate use of the reviewed policy&#39;s separate role credentials |  |

##### mcp server tool-publication revoke

Revoke pending or running candidate test authority

`gregale mcp server tool-publication revoke --id <SHA256> --request-sha256 <SHA256>`

| Flag | Meaning | |
|---|---|---|
| `--id <SHA256>` | exact publication identity | required |
| `--request-sha256 <SHA256>` | reviewed candidate test request digest | required |

#### mcp server tool-grant

Delegate one exact published tool to an existing agent connection

`gregale mcp server tool-grant <create|get|list|revoke>`

##### mcp server tool-grant create

Create an immutable expiring tool grant as the personal owner

`gregale mcp server tool-grant create --id <UUID> --connection-key <UUID> --version <SHA256> --tool <NAME> --expires-at <TIME> [--allow-invocation] [--credential-secret-ref <REF>] [--credential-connection-id <UUID>]`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | caller-retained grant UUID | required |
| `--connection-key <UUID>` | existing native agent connection key UUID | required |
| `--version <SHA256>` | exact publication version | required |
| `--tool <NAME>` | exact published tool name | required |
| `--expires-at <TIME>` | absolute RFC3339 expiry within 30 days | required |
| `--allow-invocation` | allow exact invocation within separate connection consent |  |
| `--credential-secret-ref <REF>` | existing secret:MCP_* token reference for a private invocation grant |  |
| `--credential-connection-id <UUID>` | owner-approved execution OAuth connection UUID; exclusive with secret reference |  |

##### mcp server tool-grant get

Read a retained tool grant

`gregale mcp server tool-grant get --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | exact grant UUID | required |

##### mcp server tool-grant list

List the personal account&#39;s retained tool grants

`gregale mcp server tool-grant list [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--cursor <CURSOR>` | opaque continuation |  |
| `--limit <N>` | page size 1-20 |  |

##### mcp server tool-grant revoke

Revoke a grant without deleting its identity

`gregale mcp server tool-grant revoke --id <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--id <UUID>` | exact grant UUID | required |

#### mcp server init

Create an MCP starter in Node, Go or Python

`gregale mcp server init --path <DIR> [--language <LANGUAGE>] [--runtime <RUNTIME>] [--auth <MODE>] [--issuer <URL>] [--jwks-url <URL>] [--resource <URL>] [--scopes <SCOPES>] [--tasks] [--name <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--path <DIR>` | empty destination directory | required |
| `--language <LANGUAGE>` | starter language alias | one of `node` · `go` · `python` |
| `--runtime <RUNTIME>` | starter language (node, go or python; default node) | one of `node` · `go` · `python` |
| `--auth <MODE>` | access mode (default open) | one of `open` · `external-oauth` |
| `--issuer <URL>` | HTTPS OAuth issuer for private access |  |
| `--jwks-url <URL>` | HTTPS OAuth signing-key URL |  |
| `--resource <URL>` | canonical HTTPS MCP endpoint and token audience |  |
| `--scopes <SCOPES>` | comma-separated required OAuth scopes |  |
| `--tasks` | scaffold separate web, worker and observer task projects |  |
| `--name <SLUG>` | app slug prefix and task namespace (required with --tasks) |  |

Examples:

```sh
gregale mcp server init --path ./my-mcp
gregale mcp server init --path ./my-mcp --runtime go
gregale mcp server init --path ./my-mcp --runtime python
gregale mcp server init --path ./private-mcp --auth external-oauth --issuer https://identity.example.com --jwks-url https://identity.example.com/jwks --resource https://mcp.example.com/mcp --scopes mcp:tools
gregale mcp server init --path ./reports --tasks --name reports
```

#### mcp server import

Generate Node MCP tools from selected public API operations

`gregale mcp server import --spec <FILE> --path <DIR> --server-url <URL> --operations <IDS>`

| Flag | Meaning | |
|---|---|---|
| `--spec <FILE>` | OpenAPI JSON/YAML file, or - for stdin | required |
| `--path <DIR>` | empty destination directory | required |
| `--server-url <URL>` | explicit public HTTPS API base URL | required |
| `--operations <IDS>` | comma-separated exact operation IDs | required |

Examples:

```sh
gregale mcp server import --spec api.yaml --operations listReports,getReport --server-url https://api.example.com/v1 --path ./report-tools
```

#### mcp server capabilities

Show the built-in starter contract and runtime differences

`gregale mcp server capabilities [--runtime <RUNTIME>] [--markdown]`

| Flag | Meaning | |
|---|---|---|
| `--runtime <RUNTIME>` | filter to one starter runtime | one of `node` · `go` · `python` |
| `--markdown` | render the generated starter capability reference |  |

Examples:

```sh
gregale mcp server capabilities --json
gregale mcp server capabilities --runtime python
```

#### mcp server access

Audit MCP access-policy drift and admission evidence

`gregale mcp server access <audit|history|explain>`

##### mcp server access audit

Compare source and role policy with stored account gateway rules

`gregale mcp server access audit --app <SLUG> [--path <DIR>] --auth-placement <PLACEMENT> [--algorithms <LIST>] [--release-policy <PATH>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | MCP application slug | required |
| `--path <DIR>` | reviewed source directory (default .) |  |
| `--auth-placement <PLACEMENT>` | explicit authentication placement | required; one of `gateway` · `guest-only` |
| `--algorithms <LIST>` | reviewed gateway algorithms (default RS256,ES256) |  |
| `--release-policy <PATH>` | optional confined role baselines and exclusions; tokens are not read |  |
| `--timeout <DURATION>` | overall audit deadline (default 30s, at most 2m) |  |

Examples:

```sh
gregale mcp server access audit --app my-mcp --path ./my-mcp --auth-placement gateway --json
gregale mcp server access audit --app my-mcp --auth-placement guest-only --release-policy release.json
```

##### mcp server access history

history MCP access evidence

`gregale mcp server access history [--release <VALUE>] [--limit <VALUE>] [--cursor <VALUE>] [--outcome <VALUE>] [--evidence <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--release <VALUE>` | deployment id to inspect (promotion or recovery target) (also --deployment) |  |
| `--limit <VALUE>` | MCP receipts per page, 1–50 |  |
| `--cursor <VALUE>` | next cursor from a previous page |  |
| `--outcome <VALUE>` | filter accepted or rejected receipts |  |
| `--evidence <VALUE>` | inspect an exact evidence UUID instead of deployment history |  |
| `--timeout <VALUE>` | overall read deadline, at most 2m |  |

##### mcp server access explain

explain MCP access evidence

`gregale mcp server access explain [--evidence <VALUE>] [--app <VALUE>] [--timeout <VALUE>]`

| Flag | Meaning | |
|---|---|---|
| `--evidence <VALUE>` | retained admission evidence UUID |  |
| `--app <VALUE>` | optional application slug for current convergence |  |
| `--timeout <VALUE>` | overall read deadline, at most 2m |  |

#### mcp server health

Inspect account MCP connection health

`gregale mcp server health [--app <SLUG>] [--offset <N>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | optional app filter |  |
| `--offset <N>` | issue page offset |  |
| `--timeout <DURATION>` | API deadline |  |

#### mcp server diagnostics

Summarize retained MCP transport failures

`gregale mcp server diagnostics --app <SLUG> [--route <PATH>] [--since <DURATION>] [--cursor <CURSOR>] [--limit <N>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | app slug | required |
| `--route <PATH>` | retained route label |  |
| `--since <DURATION>` | telemetry window |  |
| `--cursor <CURSOR>` | next page cursor |  |
| `--limit <N>` | rows per page |  |
| `--timeout <DURATION>` | API deadline |  |

#### mcp server validate

Validate MCP protocol and catalog compatibility

`gregale mcp server validate --url <URL> [--app <SLUG>] [--release <ID>] [--endpoint-path <PATH>] [--token-env <ENV>] [--protocol-version <VERSION>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint | required |
| `--app <SLUG>` | optional app for exact-instance probes |  |
| `--release <ID>` | deployment to qualify (also --deployment) |  |
| `--endpoint-path <PATH>` | configured MCP path |  |
| `--token-env <ENV>` | MCP token environment variable |  |
| `--protocol-version <VERSION>` | selected protocol version |  |
| `--timeout <DURATION>` | overall deadline |  |

#### mcp server test

Run reviewed MCP application smoke fixtures

`gregale mcp server test --url <URL> [--fixtures <PATH>] [--token-env <ENV>] [--allow-tool-execution] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint | required |
| `--fixtures <PATH>` | fixture JSON file |  |
| `--token-env <ENV>` | MCP token environment variable |  |
| `--allow-tool-execution` | execute reviewed tool fixtures once |  |
| `--timeout <DURATION>` | overall deadline |  |

#### mcp server deploy

Pin the candidate catalog, verify MCP discovery and promote

`gregale mcp server deploy [--path <DIR>] --name <SLUG> [--size <SIZE>] [--profile <SIZE>] [--token-env <ENV>] [--secrets-file <PATH>] [--release-policy <PATH>] [--validate-url <URL>] [--fixtures <PATH>] [--allow-tool-execution] [--access-audit <PLACEMENT>] [--access-audit-algorithms <LIST>] [--idempotency-key <KEY>] [--expected-serving-deployment <ID>] [--expected-app-id <ID>] [--require-catalog-pin] [--publication-id <SHA256>] [--require-reviewed-tools] [--mcp-task-migration-override] [--timeout <SECONDS>]`

| Flag | Meaning | |
|---|---|---|
| `--path <DIR>` | source directory (default .) |  |
| `--name <SLUG>` | app slug | required |
| `--size <SIZE>` | app RAM/CPU resource size | one of `micro` · `small` · `medium` · `large` · `xlarge` |
| `--profile <SIZE>` | deprecated: use --size |  |
| `--token-env <ENV>` | client token for external OAuth verification |  |
| `--secrets-file <PATH>` | sealed app secrets |  |
| `--release-policy <PATH>` | role-specific catalog baselines to verify before promotion |  |
| `--validate-url <URL>` | pre-upload compatibility gate endpoint |  |
| `--fixtures <PATH>` | candidate smoke fixtures |  |
| `--allow-tool-execution` | execute reviewed tool fixtures once |  |
| `--access-audit <PLACEMENT>` | optional stored-policy gate with gateway or guest-only placement | one of `gateway` · `guest-only` |
| `--access-audit-algorithms <LIST>` | reviewed gateway algorithms for --access-audit (default RS256,ES256) |  |
| `--idempotency-key <KEY>` | retry identity printed by a failed submission |  |
| `--expected-serving-deployment <ID>` | reviewed serving deployment; empty requires no serving release |  |
| `--expected-app-id <ID>` | reviewed immutable app identity |  |
| `--require-catalog-pin` | require candidate catalog integrity support |  |
| `--publication-id <SHA256>` | native private publication requiring owner-approved platform tests |  |
| `--require-reviewed-tools` | require runtime tools to match configured tool_scopes before fixtures and promotion |  |
| `--mcp-task-migration-override` | allow this deployment to replace incompatible MCP task workers once |  |
| `--timeout <SECONDS>` | deployment and verification wait timeout in seconds (default 1200) |  |

Examples:

```sh
gregale mcp server deploy --path ./my-mcp --name my-mcp --size small
```

#### mcp server overview

Inspect replicas, Task workers, observers and promotion holds

`gregale mcp server overview --app <SLUG> [--worker-app <SLUG>] [--observer-app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--release-policy <PATH>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | serving HTTP MCP application | required |
| `--worker-app <SLUG>` | optional separate durable Task worker application |  |
| `--observer-app <SLUG>` | observer to inspect (defaults to worker scaling link) |  |
| `--endpoint <PATH>` | literal MCP endpoint path (default /mcp) |  |
| `--token-env <ENV>` | MCP bearer token environment variable |  |
| `--release-policy <PATH>` | role-specific reviewed catalog baselines |  |
| `--timeout <DURATION>` | overall inspection deadline (default 30s, at most 2m) |  |

Examples:

```sh
gregale mcp server overview --app my-mcp
gregale mcp server overview --app reports-web --worker-app reports-worker --observer-app reports-observer --json
gregale mcp server overview --app my-mcp --release-policy release.json
```

#### mcp server status

Qualify serving replicas and watch health or catalog changes

`gregale mcp server status --app <SLUG> [--endpoint <PATH>] [--token-env <ENV>] [--release-policy <PATH>] [--timeout <DURATION>] [--follow] [--interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | Gregale MCP app slug | required |
| `--endpoint <PATH>` | literal MCP endpoint path (default /mcp) |  |
| `--token-env <ENV>` | MCP client bearer token environment variable |  |
| `--release-policy <PATH>` | role-specific catalog baselines and token environments |  |
| `--timeout <DURATION>` | overall replica qualification deadline (default 10s) |  |
| `--follow` | poll until interrupted and report status changes (also --watch) |  |
| `--interval <DURATION>` | poll interval with --watch (default 30s) |  |

Examples:

```sh
gregale mcp server status --app my-mcp
gregale mcp server status --app my-mcp --token-env MCP_READER_TOKEN
gregale mcp server status --app my-mcp --release-policy release.json --json
gregale mcp server status --app my-mcp --follow --interval 15s --json
```

#### mcp server doctor

Check discovery, Origin rejection, compatibility and streaming

`gregale mcp server doctor [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [--stack] [--hosting] [--path <DIR>] [--worker-app <SLUG>] [--observer-app <SLUG>] [--release-policy <PATH>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |
| `--stack` | check hosting overview and reviewed OAuth configuration |  |
| `--hosting` | run the existing Task hosting doctor |  |
| `--path <DIR>` | source configuration directory (with --stack) |  |
| `--worker-app <SLUG>` | distinct Task worker app (with --stack) |  |
| `--observer-app <SLUG>` | observer app (with --stack) |  |
| `--release-policy <PATH>` | reviewed role catalog baselines (with --stack) |  |

Examples:

```sh
gregale mcp server doctor --app my-mcp --legacy --stream-tool stream_demo
gregale mcp server doctor --stack --app reports-web --worker-app reports-worker --path ./reports/web --json
```

The streaming check is optional.

#### mcp server watch

Watch caller-visible MCP catalog definitions for drift

`gregale mcp server watch [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] --baseline <PATH> [--interval <DURATION>] [--tools] [--resources] [--prompts]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--baseline <PATH>` | contract snapshot to watch for drift | required |
| `--interval <DURATION>` | poll interval and stream reconciliation interval (default 30s) |  |
| `--tools` | subscribe to tool definition changes |  |
| `--resources` | subscribe to resource and template definition changes |  |
| `--prompts` | subscribe to prompt definition changes |  |

Examples:

```sh
gregale mcp server watch --app my-mcp --baseline gregale-mcp.lock.json
```

#### mcp server lock

Capture MCP catalog definitions without invoking anything

`gregale mcp server lock [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--out <PATH>] [--force] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing a client token |  |
| `--legacy` | use protocol 2025-11-25 |  |
| `--out <PATH>` | snapshot destination (default gregale-mcp.lock.json) |  |
| `--force` | replace an existing regular snapshot file |  |
| `--timeout <DURATION>` | total discovery timeout (default 30s) |  |

Examples:

```sh
gregale mcp server lock --app my-mcp --out baseline.json
```

Does not read resources, render prompts or invoke tools.

#### mcp server diff

Compare local MCP catalogs and report changes needing review

`gregale mcp server diff --before <PATH> --after <PATH> [--check] [--strict-catalog]`

| Flag | Meaning | |
|---|---|---|
| `--before <PATH>` | baseline MCP contract snapshot | required |
| `--after <PATH>` | candidate MCP contract snapshot | required |
| `--check` | fail on breaking changes or changes needing review |  |
| `--strict-catalog` | require review when a caller gains visibility of any catalog definition |  |

Examples:

```sh
gregale mcp server diff --before baseline.json --after candidate.json --check --json
```

### mcp client

tools · call · complete · prompts · render · resources · read · watch · status · inbox · group · wait · respond · cancel

#### mcp client tools

Discover tool schemas without invoking tools

`gregale mcp client tools [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |

Examples:

```sh
gregale mcp client tools --app my-mcp
```

#### mcp client call

Execute one discovered tool; opt in to input requests or durable tasks

`gregale mcp client call [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [--interactive] [--input-responses-file <PATH>] [--tasks] [--task-submission-key <UUID>] [--task-receipt <FILE>] [--retry-submission] [--defer-form-input] [--wait] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total request timeout (default 30s; interactive/--wait 5m) |  |
| `--interactive` | answer modern MCP input forms in the terminal |  |
| `--input-responses-file <PATH>` | JSON file with elicitation responses keyed by request ID |  |
| `--tasks` | accept modern MCP task handles for later inspection |  |
| `--task-submission-key <UUID>` | saved UUIDv7 for retrying a Task submission (requires --tasks) |  |
| `--task-receipt <FILE>` | save a private Task receipt before submission (requires --tasks) |  |
| `--retry-submission` | retry the original Task submission using an existing --task-receipt |  |
| `--defer-form-input` | allow a keyed Task to request forms for a later wait |  |
| `--wait` | wait for a task result; request cancellation on timeout |  |

Examples:

```sh
gregale mcp client call --app my-mcp --tool add --arguments '{"a":7,"b":5}'
gregale mcp client call --app my-mcp --tool report_preview --wait
gregale mcp client call --app my-mcp --tool report_preview --tasks
```

#### mcp client complete

Request bounded suggestions for a prompt or resource-template argument

`gregale mcp client complete [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--prompt <NAME>] [--resource-template <URI-TEMPLATE>] --argument <NAME> --value <TEXT> [--context <JSON>] [--context-file <PATH>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | use protocol 2025-11-25 |  |
| `--prompt <NAME>` | prompt name to complete |  |
| `--resource-template <URI-TEMPLATE>` | resource URI template to complete |  |
| `--argument <NAME>` | prompt argument or template variable name | required |
| `--value <TEXT>` | partial value; empty requests the first suggestions | required |
| `--context <JSON>` | previously resolved arguments as a JSON object |  |
| `--context-file <PATH>` | read previous arguments from a JSON file |  |
| `--timeout <DURATION>` | total completion request timeout (default 30s) |  |

Examples:

```sh
gregale mcp client complete --app my-mcp --prompt summarize --argument style --value exec
gregale mcp client complete --app my-mcp --resource-template 'customer://records/{recordId}' --argument recordId --value example-
```

#### mcp client prompts

Discover prompt definitions without rendering them

`gregale mcp client prompts [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |

Examples:

```sh
gregale mcp client prompts --app my-mcp
```

#### mcp client render

Render one explicitly selected prompt

`gregale mcp client render [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |

Examples:

```sh
gregale mcp client render --app my-mcp --prompt summarize --arguments '{"text":"weekly report"}'
```

#### mcp client resources

Discover resource and template definitions without reading contents

`gregale mcp client resources [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |

Examples:

```sh
gregale mcp client resources --app my-mcp
```

#### mcp client read

Read one explicitly selected resource URI

`gregale mcp client read [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [<app>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |

Examples:

```sh
gregale mcp client read --app my-mcp --uri 'file:///reports/current'
```

#### mcp client watch

Watch a resource for content updates or a Task receipt for status

`gregale mcp client watch [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--uri <URI>] [--task-receipt <FILE>] [--interval <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--uri <URI>` | resource URI to read and watch |  |
| `--task-receipt <FILE>` | private Task receipt for a metadata-only watch (repeatable) |  |
| `--interval <DURATION>` | poll and stream reconciliation interval (default 30s) |  |

Examples:

```sh
gregale mcp client watch --app my-mcp --uri 'file:///reports/current'
gregale mcp client watch --app my-mcp --token-env MCP_TOKEN --task-receipt ./task.json
```

#### mcp client status

Read the status or result of a previously returned task handle

`gregale mcp client status [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [--task-id <ID>] [--metadata-only] [--read-result] [--task-submission-key <UUID>] [--task-receipt <FILE>] [--receipt-dir <DIR>] [--write-input-template <FILE>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |
| `--task-id <ID>` | opaque task ID (task-get, task-wait, task-respond or task-cancel) |  |
| `--metadata-only` | show Task metadata and next action |  |
| `--read-result` | read a completed Task result from a private receipt |  |
| `--task-submission-key <UUID>` | find a retained Task by saved UUIDv7 |  |
| `--task-receipt <FILE>` | find a retained Task from a private receipt (repeatable with --metadata-only) |  |
| `--receipt-dir <DIR>` | list private Task receipts in one directory (with --metadata-only) |  |
| `--write-input-template <FILE>` | write pending forms to a new private file |  |

Examples:

```sh
gregale mcp client status --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840
```

#### mcp client inbox

List your retained Task metadata on a server

`gregale mcp client inbox [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--status <STATUS>] [--limit <N>] [--cursor <CURSOR>] [--follow] [--once] [--wait-timeout <DURATION>] [--checkpoint-file <FILE>] [--interval <DURATION>] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--status <STATUS>` | filter by retained Task status | one of `working` · `input_required` · `completed` · `failed` · `cancelled` |
| `--limit <N>` | maximum entries on this page (1–50, default 20) |  |
| `--cursor <CURSOR>` | nextCursor from the previous page (single-page reads) |  |
| `--follow` | follow new and changed inbox entries as JSON lines (also --watch) |  |
| `--once` | exit after printing one inbox event (requires --watch) |  |
| `--wait-timeout <DURATION>` | total time to wait for the first event (requires --watch --once) |  |
| `--checkpoint-file <FILE>` | save inbox watch progress to a private file (requires --watch) |  |
| `--interval <DURATION>` | time between watch scans (1s–1h, default 30s) |  |
| `--timeout <DURATION>` | deadline for one inbox read or watch scan (default 30s) |  |

Examples:

```sh
gregale mcp client inbox --app my-mcp --token-env MCP_TOKEN --status input_required
gregale mcp client inbox --app my-mcp --token-env MCP_TOKEN --status input_required --watch
```

#### mcp client group

status · stop · watch · ack · submit · review · respond

`gregale mcp client group <status|stop|watch|ack|submit|review|respond>`

##### mcp client group status

Read the current status of a saved Node SDK Task group

`gregale mcp client group status --url <URL> --token-env <ENV> --group <DIR> [--include-results] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint URL used to save the group | required |
| `--token-env <ENV>` | environment variable containing a current MCP client token | required |
| `--group <DIR>` | private group directory saved by the Node SDK | required |
| `--include-results` | include retained results and execution errors |  |
| `--timeout <DURATION>` | total Task read deadline (default 30s) |  |

Examples:

```sh
gregale mcp client group status --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports
```

##### mcp client group stop

Stop a saved Node SDK Task group and request cancellation

`gregale mcp client group stop --url <URL> --token-env <ENV> --group <DIR> [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint URL used to save the group | required |
| `--token-env <ENV>` | environment variable containing a current MCP client token | required |
| `--group <DIR>` | private group directory saved by the Node SDK | required |
| `--timeout <DURATION>` | total group stop deadline (default 30s) |  |

Examples:

```sh
gregale mcp client group stop --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports
```

##### mcp client group watch

Stream status changes of a saved Node SDK Task group

`gregale mcp client group watch --url <URL> --token-env <ENV> --group <DIR> [--interval <DURATION>] [--timeout <DURATION>] [--resume]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint URL used to save the group | required |
| `--token-env <ENV>` | environment variable containing a current MCP client token | required |
| `--group <DIR>` | private group directory saved by the Node SDK | required |
| `--interval <DURATION>` | polling interval when a stream is unavailable (default 2s) |  |
| `--timeout <DURATION>` | total group watch deadline (default 2m) |  |
| `--resume` | skip updates acknowledged from the CLI or Node SDK |  |

Examples:

```sh
gregale mcp client group watch --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports
```

##### mcp client group ack

Acknowledge a handled update in a saved Task group

`gregale mcp client group ack --group <DIR> --update-id <ID>`

| Flag | Meaning | |
|---|---|---|
| `--group <DIR>` | private group directory saved by the Node SDK | required |
| `--update-id <ID>` | updateId from a Task group watch event | required |

Examples:

```sh
gregale mcp client group ack --group ./reports --update-id UPDATE_ID
```

##### mcp client group submit

Submit or continue a recoverable group of owner-bound Tasks

`gregale mcp client group submit --url <URL> --token-env <ENV> --group <DIR> --plan <FILE> [--retry-unconfirmed] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint URL for the group | required |
| `--token-env <ENV>` | environment variable containing a current MCP client token | required |
| `--group <DIR>` | private interoperable Task group directory | required |
| `--plan <FILE>` | JSON file with the original tool calls in order | required |
| `--retry-unconfirmed` | retry recorded submissions after a Task-not-found lookup |  |
| `--timeout <DURATION>` | total group submission deadline (default 30s) |  |

Examples:

```sh
gregale mcp client group submit --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports --plan ./calls.json
```

##### mcp client group review

Export private reviewed-input templates for paused Task group members

`gregale mcp client group review --url <URL> --token-env <ENV> --group <DIR> --out-dir <DIR> [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint URL used to save the group | required |
| `--token-env <ENV>` | environment variable containing a current MCP client token | required |
| `--group <DIR>` | private interoperable Task group directory | required |
| `--out-dir <DIR>` | private directory for new reviewed-input templates | required |
| `--timeout <DURATION>` | total group review deadline (default 30s) |  |

Examples:

```sh
gregale mcp client group review --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports --out-dir ./reviews
```

##### mcp client group respond

Apply selected reviewed inputs to Tasks in a saved group

`gregale mcp client group respond --url <URL> --token-env <ENV> --group <DIR> --reviewed-input-file <FILE>... [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | MCP endpoint URL used to save the group | required |
| `--token-env <ENV>` | environment variable containing a current MCP client token | required |
| `--group <DIR>` | private interoperable Task group directory | required |
| `--reviewed-input-file <FILE>` | private completed review file (repeatable) | required |
| `--timeout <DURATION>` | total group response deadline (default 30s) |  |

Examples:

```sh
gregale mcp client group respond --url https://reports.example.com/mcp --token-env MCP_TOKEN --group ./reports --reviewed-input-file ./reviews/member-0-input.json --reviewed-input-file ./reviews/member-2-input.json
```

#### mcp client wait

Resume waiting for a task to finish

`gregale mcp client wait [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [--task-id <ID>] [--task-receipt <FILE>] [--interactive] [--input-responses-file <PATH>] [--reviewed-input-file <FILE>] [--cancel-on-timeout] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total task wait timeout (default 5m) |  |
| `--task-id <ID>` | opaque task ID (task-get, task-wait, task-respond or task-cancel) |  |
| `--task-receipt <FILE>` | resume a retained Task from a private receipt instead of supplying the Task ID |  |
| `--interactive` | answer modern MCP task input forms in the terminal |  |
| `--input-responses-file <PATH>` | JSON file with elicitation responses keyed by request ID |  |
| `--reviewed-input-file <FILE>` | answer forms from a reviewed private Task input template |  |
| `--cancel-on-timeout` | request cancellation when the resumed wait times out |  |

Examples:

```sh
gregale mcp client wait --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840
gregale mcp client wait --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840 --interactive
```

#### mcp client respond

Submit reviewed Task input and return a status snapshot

`gregale mcp client respond [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--task-receipt <FILE>] [--task-id <ID>] --reviewed-input-file <FILE> [--timeout <DURATION>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--task-receipt <FILE>` | private receipt for the retained Task |  |
| `--task-id <ID>` | Task ID from the inbox or a Task submission |  |
| `--reviewed-input-file <FILE>` | answer forms from a reviewed private Task input template | required |
| `--timeout <DURATION>` | total request timeout (default 30s) |  |

Examples:

```sh
gregale mcp client respond --app my-mcp --token-env MCP_TOKEN --task-receipt ./task.json --reviewed-input-file ./reviewed-input.json
gregale mcp client respond --app my-mcp --token-env MCP_TOKEN --task-id 786512e2-9e0d-44bd-8f29-789f320fe840 --reviewed-input-file ./reviewed-input.json
```

#### mcp client cancel

Request cooperative cancellation of a previously returned task

`gregale mcp client cancel [--url <URL>] [--app <SLUG>] [--endpoint <PATH>] [--token-env <ENV>] [--legacy] [--tool <NAME>] [--uri <URI>] [--prompt <NAME>] [--stream-tool <NAME>] [--arguments <JSON>] [--arguments-file <PATH>] [--name <NAME>] [--timeout <DURATION>] [--task-id <ID>] [--task-receipt <FILE>] [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--url <URL>` | full MCP endpoint URL |  |
| `--app <SLUG>` | resolve a Gregale app&#39;s public endpoint |  |
| `--endpoint <PATH>` | endpoint path with --app (default /mcp) |  |
| `--token-env <ENV>` | environment variable containing an MCP client token |  |
| `--legacy` | check legacy compatibility (doctor), or use protocol 2025-11-25 |  |
| `--tool <NAME>` | tool to execute (call) |  |
| `--uri <URI>` | resource URI to read (resource-read) |  |
| `--prompt <NAME>` | prompt to render (prompt-get) |  |
| `--stream-tool <NAME>` | explicitly execute a tool to verify live progress (doctor) |  |
| `--arguments <JSON>` | tool or prompt arguments as a JSON object |  |
| `--arguments-file <PATH>` | JSON file containing tool or prompt arguments |  |
| `--name <NAME>` | connection name (config) |  |
| `--timeout <DURATION>` | total diagnostic timeout (default 30s) |  |
| `--task-id <ID>` | opaque task ID (task-get, task-wait, task-respond or task-cancel) |  |
| `--task-receipt <FILE>` | cancel a retained Task from a private receipt instead of supplying the Task ID |  |

Examples:

```sh
gregale mcp client cancel --app my-mcp --task-id 786512e2-9e0d-44bd-8f29-789f320fe840
gregale mcp client cancel --app my-mcp --task-receipt ./task.json --token-env MCP_TOKEN
```

### mcp readiness

Check deployment public MCP readiness without executing tools

`gregale mcp readiness [notification|reminder|attention|pagerduty|fallback|maintenance|incidents|policy] --app <SLUG> --release <UUID> [--endpoint <PATH>] [--token-env <ENV>] [--baseline <PATH>] [--record] [--role <NAME>] [--legacy] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--release <UUID>` | deployment UUID (also --deployment) | required |
| `--endpoint <PATH>` | MCP path (default /mcp) |  |
| `--token-env <ENV>` | dedicated scoped probe token variable |  |
| `--baseline <PATH>` | expected role-visible MCP catalog lock |  |
| `--record` | run and retain a server-side policy-bound probe |  |
| `--role <NAME>` | configured probe role with --record (default default) |  |
| `--legacy` | use the legacy protocol |  |
| `--timeout <DURATION>` | overall deadline up to 30s |  |

Examples:

```sh
gregale mcp readiness --app my-mcp --release <uuid> --token-env MCP_PROBE_TOKEN --baseline gregale-mcp.lock.json --json
```

#### mcp readiness notification

Inspect readiness notification queues and recover blocked delivery

`gregale mcp readiness notification <list|retry|abandon>`

##### mcp readiness notification list

Show queue heads, age and delivery blockers

`gregale mcp readiness notification list --app <SLUG> [--env <SCOPE>] [--cursor <UUID>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment; includes all-environment rules (also --scope) |  |
| `--cursor <UUID>` | rule UUID cursor (also --after) |  |
| `--limit <N>` | page size 1–50 |  |

##### mcp readiness notification retry

Make a failed head eligible for the next evaluator pass

`gregale mcp readiness notification retry [--destination <primary|fallback>] --app <SLUG> --event <UUID> --expected-version <N> --request-id <UUID> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--destination <primary|fallback>` | receiver queue; omit for the whole event |  |
| `--app <SLUG>` | owning app slug | required |
| `--event <UUID>` | head event | required |
| `--expected-version <N>` | current head delivery version | required |
| `--request-id <UUID>` | stable request ID; reuse on retries | required |
| `--reason <TEXT>` | operator reason | required |

##### mcp readiness notification abandon

Permanently stop a head notification and allow the queue to advance

`gregale mcp readiness notification abandon [--destination <primary|fallback>] --app <SLUG> --event <UUID> --expected-version <N> --request-id <UUID> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--destination <primary|fallback>` | receiver queue; omit for the whole event |  |
| `--app <SLUG>` | owning app slug | required |
| `--event <UUID>` | head event | required |
| `--expected-version <N>` | current head delivery version | required |
| `--request-id <UUID>` | stable request ID; reuse on retries | required |
| `--reason <TEXT>` | operator reason | required |

#### mcp readiness reminder

Configure reminder defaults for future incidents

`gregale mcp readiness reminder <get|set|disable>`

##### mcp readiness reminder get

Read the rule reminder defaults

`gregale mcp readiness reminder get --app <SLUG> --rule <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |

##### mcp readiness reminder set

Set reminders inherited by new incidents

`gregale mcp readiness reminder set --app <SLUG> --rule <UUID> --expected-version <N> --interval-seconds <N> --max-reminders <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--interval-seconds <N>` | reminder interval, 60–86400 seconds | required |
| `--max-reminders <N>` | per-incident reminder budget, 1–10 | required |

##### mcp readiness reminder disable

Disable reminders for future incidents

`gregale mcp readiness reminder disable --app <SLUG> --rule <UUID> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |

#### mcp readiness attention

Acknowledge readiness incidents and configure bounded reminders

`gregale mcp readiness attention <reopen|list|history|ack|configure>`

##### mcp readiness attention reopen

Release acknowledgement and preserve its history

`gregale mcp readiness attention reopen --app <SLUG> --incident <UUID> --expected-version <N> --request-id <UUID> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--incident <UUID>` | incident | required |
| `--expected-version <N>` | current attention version | required |
| `--request-id <UUID>` | stable decision UUID; reuse on retries | required |
| `--reason <TEXT>` | operator reason | required |

##### mcp readiness attention list

List open incidents and attention state

`gregale mcp readiness attention list --app <SLUG> [--env <SCOPE>] [--cursor <UUID>] [--limit <N>] [--include-resolved]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment; includes all-environment incidents (also --scope) |  |
| `--cursor <UUID>` | incident UUID cursor (also --after) |  |
| `--limit <N>` | page size 1–50 |  |
| `--include-resolved` | include resolved incident attention |  |

##### mcp readiness attention history

List retained acknowledgement and policy decisions

`gregale mcp readiness attention history --app <SLUG> --incident <UUID> [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--incident <UUID>` | incident | required |
| `--cursor <CURSOR>` | attention history cursor (also --before) |  |
| `--limit <N>` | page size 1–50 |  |

##### mcp readiness attention ack

Record ownership without changing readiness

`gregale mcp readiness attention ack --app <SLUG> --incident <UUID> --expected-version <N> --request-id <UUID> --reason <TEXT> [--expires-at <TIME>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--incident <UUID>` | incident | required |
| `--expected-version <N>` | current attention version | required |
| `--request-id <UUID>` | stable decision UUID; reuse on retries | required |
| `--reason <TEXT>` | operator reason | required |
| `--expires-at <TIME>` | optional absolute RFC3339 expiry |  |

##### mcp readiness attention configure

Set a finite reminder interval and lifetime budget

`gregale mcp readiness attention configure --app <SLUG> --incident <UUID> --expected-version <N> --request-id <UUID> --reason <TEXT> --interval <DURATION> --max-reminders <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--incident <UUID>` | incident | required |
| `--expected-version <N>` | current attention version | required |
| `--request-id <UUID>` | stable decision UUID; reuse on retries | required |
| `--reason <TEXT>` | operator reason | required |
| `--interval <DURATION>` | whole-second interval 1m–24h; zero disables | required |
| `--max-reminders <N>` | lifetime limit 1–10; zero disables | required |

#### mcp readiness pagerduty

Configure native PagerDuty readiness incidents

`gregale mcp readiness pagerduty <acknowledgements|get|set|disable>`

##### mcp readiness pagerduty acknowledgements

Sync signed PagerDuty acknowledgements into readiness reminders

`gregale mcp readiness pagerduty acknowledgements <get|set|disable|events>`

###### mcp readiness pagerduty acknowledgements get

Read masked webhook configuration

`gregale mcp readiness pagerduty acknowledgements get --app <SLUG> --rule <UUID> [--destination <primary|fallback>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--destination <primary|fallback>` | native PagerDuty receiver |  |

###### mcp readiness pagerduty acknowledgements set

Bind a service and webhook subscription signing secret

`gregale mcp readiness pagerduty acknowledgements set --app <SLUG> --rule <UUID> --expected-version <N> [--destination <primary|fallback>] [--expected-pagerduty-version <N>] [--expected-fallback-version <N>] --service-id <ID> --secret-env <ENV> [--sync-unacknowledgements]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--destination <primary|fallback>` | native PagerDuty receiver; default primary |  |
| `--expected-pagerduty-version <N>` | current native primary version; required for primary |  |
| `--expected-fallback-version <N>` | current fallback version; required for fallback |  |
| `--service-id <ID>` | PagerDuty service ID | required |
| `--secret-env <ENV>` | environment variable containing the webhook signing secret | required |
| `--sync-unacknowledgements` | resume bounded reminders after matching provider unacknowledgements (opt-in) |  |

###### mcp readiness pagerduty acknowledgements disable

Revoke webhook signing credentials immediately

`gregale mcp readiness pagerduty acknowledgements disable --app <SLUG> --rule <UUID> --expected-version <N> [--destination <primary|fallback>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--destination <primary|fallback>` | native PagerDuty receiver; omission selects the original callback binding |  |

###### mcp readiness pagerduty acknowledgements events

Page through durable provider acknowledgement receipts

`gregale mcp readiness pagerduty acknowledgements events --app <SLUG> --rule <UUID> [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--cursor <CURSOR>` | opaque event cursor (also --before) |  |
| `--limit <N>` | page size 1–50 |  |

##### mcp readiness pagerduty get

Read masked PagerDuty settings

`gregale mcp readiness pagerduty get --app <SLUG> --rule <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |

##### mcp readiness pagerduty set

Use PagerDuty as primary for unattempted incidents

`gregale mcp readiness pagerduty set --app <SLUG> --rule <UUID> --expected-version <N> --key-env <ENV> [--region <us|eu>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |
| `--key-env <ENV>` | environment variable containing the integration key | required |
| `--region <us|eu>` | PagerDuty Events API region (default us) |  |

##### mcp readiness pagerduty disable

Restore webhook primary for unattempted incidents

`gregale mcp readiness pagerduty disable --app <SLUG> --rule <UUID> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule | required |
| `--expected-version <N>` | current reminder defaults version | required |

#### mcp readiness fallback

Configure webhook or native PagerDuty readiness fallback

`gregale mcp readiness fallback <get|set|disable>`

##### mcp readiness fallback get

Read the masked fallback policy

`gregale mcp readiness fallback get --app <SLUG> --rule <UUID>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule UUID | required |

##### mcp readiness fallback set

Enable fallback for incidents not yet attempted

`gregale mcp readiness fallback set --app <SLUG> --rule <UUID> --expected-version <N> [--provider <webhook|pagerduty>] [--webhook-url <URL>] [--secret-env <VAR>] [--key-env <VAR>] [--region <us|eu>] --after-failures <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule UUID | required |
| `--expected-version <N>` | current fallback policy version | required |
| `--provider <webhook|pagerduty>` | fallback provider; default webhook |  |
| `--webhook-url <URL>` | public HTTP(S) receiver for webhook fallback |  |
| `--secret-env <VAR>` | environment variable holding webhook signing secret |  |
| `--key-env <VAR>` | environment variable holding PagerDuty integration key |  |
| `--region <us|eu>` | PagerDuty region; default us |  |
| `--after-failures <N>` | completed primary failures, 1–10 | required |

##### mcp readiness fallback disable

Disable fallback for new incidents

`gregale mcp readiness fallback disable --app <SLUG> --rule <UUID> --expected-version <N>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--rule <UUID>` | readiness alert rule UUID | required |
| `--expected-version <N>` | current fallback policy version | required |

#### mcp readiness maintenance

Silence MCP readiness notifications (alert rules still deliver)

`gregale mcp readiness maintenance <list|create|cancel>`

##### mcp readiness maintenance list

List maintenance windows including expired and cancelled history

`gregale mcp readiness maintenance list --app <SLUG> [--env <SCOPE>] [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |
| `--cursor <CURSOR>` | history cursor (also --before) |  |
| `--limit <N>` | page size 1–50 |  |

##### mcp readiness maintenance create

Silence MCP readiness notifications while still recording incidents

`gregale mcp readiness maintenance create --app <SLUG> [--env <SCOPE>] [--since <TIME>] [--until <TIME>] [--duration <DURATION>] --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | exact environment (default default) (also --scope) |  |
| `--since <TIME>` | RFC3339 start (default now) (also --start) |  |
| `--until <TIME>` | RFC3339 end; mutually exclusive with duration (also --end) |  |
| `--duration <DURATION>` | duration from start up to 720h |  |
| `--reason <TEXT>` | maintenance reason | required |

##### mcp readiness maintenance cancel

End a window and retain cancellation attribution

`gregale mcp readiness maintenance cancel --app <SLUG> --id <UUID> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--id <UUID>` | maintenance window | required |
| `--reason <TEXT>` | cancellation reason | required |

#### mcp readiness incidents

List readiness events with incident and notification status

`gregale mcp readiness incidents --app <SLUG> [--env <SCOPE>] [--cursor <CURSOR>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default; empty selects all) (also --scope) |  |
| `--cursor <CURSOR>` | timeline cursor (also --before) |  |
| `--limit <N>` | page size 1–50 |  |

#### mcp readiness policy

Manage environment readiness policies

`gregale mcp readiness policy <history|diff|restore|get|set>`

##### mcp readiness policy history

List environment policy revisions

`gregale mcp readiness policy history --app <SLUG> [--env <SCOPE>] [--before-revision <UUID>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |
| `--before-revision <UUID>` | history page cursor |  |
| `--limit <N>` | page size 1–50 (default 20) |  |

##### mcp readiness policy diff

Compare historical policy configuration

`gregale mcp readiness policy diff --app <SLUG> [--env <SCOPE>] --from-revision <UUID> [--to-revision <UUID>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |
| `--from-revision <UUID>` | historical revision | required |
| `--to-revision <UUID>` | comparison revision (default current) |  |

##### mcp readiness policy restore

Restore as a new revision requiring fresh evidence

`gregale mcp readiness policy restore --app <SLUG> [--env <SCOPE>] --revision <UUID> --expected-revision <UUID> --reason <TEXT>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |
| `--revision <UUID>` | historical revision | required |
| `--expected-revision <UUID>` | current policy revision CAS | required |
| `--reason <TEXT>` | audit reason | required |

##### mcp readiness policy get

Read an environment policy

`gregale mcp readiness policy get --app <SLUG> [--env <SCOPE>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |

##### mcp readiness policy set

Save a reviewed environment policy with revision CAS

`gregale mcp readiness policy set --app <SLUG> [--env <SCOPE>] --file <PATH>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | owning app slug | required |
| `--env <SCOPE>` | environment (default default) (also --scope) |  |
| `--file <PATH>` | reviewed policy JSON | required |

### mcp approval

get · set

#### mcp approval get

Show or choose what your agents ask a person to approve

`gregale mcp approval get [--set <LIST>] [--reset] [<list>]`

| Flag | Meaning | |
|---|---|---|
| `--set <LIST>` | kinds of action to approve: delete, production, credentials, billing, undo, all or none |  |
| `--reset` | return to the platform default (billing only) |  |

Examples:

```sh
gregale mcp approval get
gregale mcp approval set delete,production,billing
gregale mcp approval set all
gregale mcp approval set --reset
```

By default an agent asks a person only before billing changes; everything else it does without waiting. Choose more here for every agent of the account that did not choose its own, existing ones included.

Categories: delete, production, credentials, billing, undo; all or none. An undo also asks when production or delete is chosen.

An organization&#39;s approval floor and an agent&#39;s monthly budget still apply whatever you choose.

Changing it needs an admin credential; an agent key cannot.

#### mcp approval set

Show or choose what your agents ask a person to approve

`gregale mcp approval set [--set <LIST>] [--reset] [<list>]`

| Flag | Meaning | |
|---|---|---|
| `--set <LIST>` | kinds of action to approve: delete, production, credentials, billing, undo, all or none |  |
| `--reset` | return to the platform default (billing only) |  |

Examples:

```sh
gregale mcp approval get
gregale mcp approval set delete,production,billing
gregale mcp approval set all
gregale mcp approval set --reset
```

By default an agent asks a person only before billing changes; everything else it does without waiting. Choose more here for every agent of the account that did not choose its own, existing ones included.

Categories: delete, production, credentials, billing, undo; all or none. An undo also asks when production or delete is chosen.

An organization&#39;s approval floor and an agent&#39;s monthly budget still apply whatever you choose.

Changing it needs an admin credential; an agent key cannot.

### mcp observer

Validate observer credentials, namespace and metric readiness

#### mcp observer setup

Inspect the observer and optionally ensure minimum one replica

`gregale mcp observer setup --app <SLUG> --worker-app <SLUG> [--config <PATH>] [--apply]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | observer worker app slug | required |
| `--worker-app <SLUG>` | task worker app slug | required |
| `--config <PATH>` | local MCP source config (default gregale-mcp.json) |  |
| `--apply` | ensure at least one configured observer replica |  |

#### mcp observer status

Read observer configuration and heartbeat freshness

`gregale mcp observer status [--app <SLUG>] --worker-app <SLUG> [--config <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | observer slug (defaults to linked observer) |  |
| `--worker-app <SLUG>` | task worker app slug | required |
| `--config <PATH>` | optional local MCP source config |  |


## agent

Put an agent on your site, configure hosted MCP and manage missions

`gregale agent [<subcommand>]`

### agent create

Create and deploy an agent with a chat page and spending caps

`gregale agent create [--path <DIR>] [--prompt <TEXT>] [--site <ORIGIN>] [--daily-cost <USD>] [--visitor-daily-tokens <N>] [--key-env <NAME>] [--key-stdin] [--key-file <PATH>] [--integration <ID>] <name>`

| Flag | Meaning | |
|---|---|---|
| `--path <DIR>` | project directory (default ./&lt;name&gt;) |  |
| `--prompt <TEXT>` | the agent&#39;s instructions, written to agent.md |  |
| `--site <ORIGIN>` | site that may show the chat, such as https://www.example.com (repeat) |  |
| `--daily-cost <USD>` | what the agent may spend per UTC day, in USD (default 5) |  |
| `--visitor-daily-tokens <N>` | tokens one visitor may use per UTC day (default 200000) |  |
| `--key-env <NAME>` | environment variable holding the Anthropic key |  |
| `--key-stdin` | read the Anthropic key from stdin |  |
| `--key-file <PATH>` | file holding the Anthropic key |  |
| `--integration <ID>` | existing Anthropic AI integration to use; its key and caps stay as they are |  |

Examples:

```sh
gregale agent create support --site https://www.example.com
gregale agent create support --prompt "Answer questions about our store." --daily-cost 2
```

Writes the agent to ./&lt;name&gt;, creates its app and an AI integration of its own, caps what it may spend, and deploys it.

The app is public: visitors have no Gregale key. The caps and the starter&#39;s limits protect it.

The Anthropic key comes from ANTHROPIC_API_KEY, a key flag or a hidden prompt. It goes to the AI gateway, not into the app.

If it stops halfway, run the same command again.


## account

Manage your account, MFA and data exports

`gregale account [<subcommand>]`

### account mfa

Set up and manage multi-factor authentication

MFA actions open a signed-in browser form. Enter codes and passwords there. No CLI API key is needed; --json returns the URL and requires_browser. Legacy code, password and QR-output arguments are accepted for compatibility but are not submitted or exported.

#### account mfa enroll

Open authenticator setup in the browser

`gregale account mfa enroll [--qr-out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--qr-out <PATH>` | legacy option; the browser displays the QR code |  |

#### account mfa confirm

Open enrollment confirmation in the browser

`gregale account mfa confirm [--code <CODE>] [<6-digit-code>]`

| Flag | Meaning | |
|---|---|---|
| `--code <CODE>` | legacy option; enter the code in the browser |  |

#### account mfa verify

Open authenticator verification in the browser

`gregale account mfa verify [--code <CODE>] [<6-digit-code>]`

| Flag | Meaning | |
|---|---|---|
| `--code <CODE>` | legacy option; enter the code in the browser |  |

#### account mfa recover

Open recovery in the browser

`gregale account mfa recover [--code <CODE>] [<recovery-code>]`

| Flag | Meaning | |
|---|---|---|
| `--code <CODE>` | legacy option; enter the code in the browser |  |

#### account mfa disable

Open MFA removal in the browser

`gregale account mfa disable [--password <PASSWORD>] [--recovery-code <CODE>]`

| Flag | Meaning | |
|---|---|---|
| `--password <PASSWORD>` | legacy option; enter the password in the browser |  |
| `--recovery-code <CODE>` | legacy option; enter the recovery code in the browser |  |

#### account mfa rotate

Open new recovery codes in the browser

`gregale account mfa rotate`

Your current recovery codes stop working.

### account dpa

Print the Data Processing Agreement template

`gregale account dpa [get] [-o <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `-o <PATH>` | write the DPA template to a file |  |

Placeholders are filled when the agreement is signed.

#### account dpa get

Print the Data Processing Agreement template

`gregale account dpa get [-o <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `-o <PATH>` | write the DPA template to a file |  |

Placeholders are filled when the agreement is signed.

### account health

Show what may stop your account from working

Examples:

```sh
gregale account health get
gregale account health get --json
```

Lists restrictions, problems that keep recurring, failed deployments, custom-domain problems and refused API requests, like the dashboard&#39;s account health page.

#### account health get

Show what may stop your account from working

`gregale account health get`

Examples:

```sh
gregale account health get
gregale account health get --json
```

Lists restrictions, problems that keep recurring, failed deployments, custom-domain problems and refused API requests, like the dashboard&#39;s account health page.

### account export

Export account data (GDPR)

`gregale account export [-o <PATH>] [--no-secrets] [--force]`

| Flag | Meaning | |
|---|---|---|
| `-o <PATH>` | output file |  |
| `--no-secrets` | exclude the sealed-secret ciphertext slice |  |
| `--force` | replace the output file if it exists |  |

### account delete

Schedule account deletion

`gregale account delete [-q] [--quiet] [--yes]`

| Flag | Meaning | |
|---|---|---|
| `-q` | skip the confirmation prompt |  |
| `--quiet` | confirm account deletion without prompting |  |
| `--yes` | confirm account deletion without prompting |  |

### account restore

Cancel a pending deletion

### account status

Show account status

### account update

Set your display name

`gregale account update [--name <NAME>] [--clear-name]`

| Flag | Meaning | |
|---|---|---|
| `--name <NAME>` | display name shown to org members (at most 80 characters) |  |
| `--clear-name` | remove the display name |  |

### account sessions

List or sign out browser sessions

#### account sessions list

List signed-in browsers

`gregale account sessions list`

#### account sessions revoke

Sign out one browser session, or all of them

`gregale account sessions revoke [--all] [--yes] [SESSION_ID]`

| Flag | Meaning | |
|---|---|---|
| `--all` | sign out every browser |  |
| `--yes` | with --all, sign out without prompting |  |

API keys keep working.

### account email

Verify or change your sign-in email

#### account email verify

Send a new email verification link, or confirm one

`gregale account email verify [LINK|TOKEN]`

Examples:

```sh
gregale account email verify
gregale account email verify 'https://gregale.dev/v1/auth/verify-email?token=...'
```

With no argument, mails a new 24-hour link. With the link from that mail (or its token), verifies the address without a browser, using this CLI&#39;s credentials. A link sent for another account, or by another Gregale, is refused without being used up.

#### account email update

Open the sign-in email change form in the browser

`gregale account email update`

A confirmation link goes to the new address.

### account password

Change your password

#### account password update

Open the password change form in the browser

`gregale account password update`

### account provider

Show how you can sign in

#### account provider list

List your password, two-factor and linked Google/GitHub sign-ins

`gregale account provider list`

### account activity

Show sign-ins and security changes

#### account activity list

List sign-ins, credential and security changes of the last 90 days

`gregale account activity list`

Shows the newest 100 events.


## org

Manage orgs, members and invitations

`gregale org [<subcommand>]`

### org agent

Show or set whether agents may act in the org

#### org agent policy

Show or set whether agents may act in the org

`gregale org agent policy <get|set>`

The policy also caps the capabilities agents may hold beyond inspection.

##### org agent policy get

Show the org&#39;s agent policy

`gregale org agent policy get --org <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

##### org agent policy set

Allow or deny agents and cap their capabilities

`gregale org agent policy set --org <SLUG> --agents <allow|deny> [--capabilities <LIST>] [--approvals <LIST>] [--approval-channels <NAMES>] [--max-budget <USD>] [--clear-max-budget]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--agents <allow|deny>` | allow or deny agents in the org | required |
| `--capabilities <LIST>` | comma-separated capabilities agents may get: deploy:write, secrets:request, storage:manage, postgres:manage; empty for read-only |  |
| `--approvals <LIST>` | kinds of action every agent must have a person approve: delete, production, credentials, billing, all or none |  |
| `--approval-channels <NAMES>` | comma-separated names of your notification channels that also get the org&#39;s agents&#39; approval requests; empty for none |  |
| `--max-budget <USD>` | ceiling on every agent&#39;s monthly budget for always-on capacity, in US dollars |  |
| `--clear-max-budget` | remove the ceiling on agents&#39; budgets |  |

Examples:

```sh
gregale org agent policy set --org acme --agents allow --capabilities deploy:write,secrets:request
gregale org agent policy set --org acme --agents deny
```

Owners and admins only. Without --capabilities, an allowed policy keeps its current capabilities.

Revokes, at once, the agent connections the new policy no longer allows.

### org support

See and revoke support access to the org&#39;s apps; reject requests

Support access lets Gregale support deploy the production branch, retry, cancel, roll back and restart the org&#39;s apps for a limited time. It never reaches secrets, configuration, members, keys or billing.

Granting and approving need a signed-in browser: use the dashboard&#39;s Support access page.

#### org support list

List support grants and open requests

`gregale org support list --org <SLUG> [--json]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--json` | Print JSON |  |

Examples:

```sh
gregale org support list --org acme
```

#### org support revoke

End a support grant now

`gregale org support revoke --org <SLUG> GRANT_ID`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

Examples:

```sh
gregale org support revoke --org acme 3f2a…
```

Owners and admins only. An API key may revoke: taking access away is always safe.

#### org support reject

Reject a support access request

`gregale org support reject --org <SLUG> REQUEST_ID`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

Owners and admins only.

#### org support approve

Print the dashboard page that grants or approves support access

`gregale org support approve --org <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

### org invitation

Manage org invitations

#### org invitation accept

Accept an invitation

`gregale org invitation accept <token>`

#### org invitation peek

Look up an invitation by token

`gregale org invitation peek <token>`

#### org invitation list

List pending invitations

`gregale org invitation list --org <SLUG> [--limit <N>] [--all]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--limit <N>` | max rows (1..200) |  |
| `--all` | list invitations in every state |  |

#### org invitation revoke

Revoke a pending invitation

`gregale org invitation revoke --org <SLUG> --invitation <ID>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--invitation <ID>` | invitation ID | required |

### org key

Manage org API keys

#### org key list

List org API keys

`gregale org key list --org <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

#### org key create

Create an org API key; the plaintext is shown once

`gregale org key create --org <SLUG> [--label <TEXT>] [--scopes <SCOPES>] [--role <ROLE>] [--projects <SLUG,...>] [--approvals <LIST>] <label>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--label <TEXT>` | key label (same as the positional label; kept for scripts) |  |
| `--scopes <SCOPES>` | comma-separated scopes (default admin) |  |
| `--role <ROLE>` | cap on the organization role the key acts with (default: follows your role) | one of `admin` · `developer` · `viewer` · `billing` |
| `--projects <SLUG,...>` | limit an agent key to these projects (comma-separated slugs) |  |
| `--approvals <LIST>` | kinds of action an agent key must have a person approve: delete, production, credentials, billing, undo, all or none (default: the account&#39;s, billing only unless changed) |  |

#### org key get

Show one org API key

`gregale org key get --org <SLUG> <key-id>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

#### org key delete

Revoke an org API key

`gregale org key delete --org <SLUG> <key-id>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

#### org key rotate

Rotate an org API key; the new plaintext is shown once

`gregale org key rotate --org <SLUG> [--label <TEXT>] <key-id>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--label <TEXT>` | new label (empty keeps the current one) |  |

### org members

Manage org members

#### org members update

Change a member&#39;s role

`gregale org members update --org <SLUG> --user <USER-ID> --role <ROLE>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--user <USER-ID>` | member user ID | required |
| `--role <ROLE>` | new role (owner is rejected) | required; one of `admin` · `developer` · `viewer` · `billing` |

#### org members list

List org members

`gregale org members list [--org <SLUG>] [slug]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug |  |

#### org members invite

Invite a member by email

`gregale org members invite --org <SLUG> --email <ADDR> [--role <ROLE>] [--no-email]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--email <ADDR>` | invitee email | required |
| `--role <ROLE>` | role (default developer; owner is rejected) | one of `admin` · `developer` · `viewer` · `billing` |
| `--no-email` | do not email the invitee; send them the printed token yourself |  |

#### org members delete

Remove a member

`gregale org members delete --org <SLUG> --user <USER-ID>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--user <USER-ID>` | member user ID | required |

### org owner

set · grant · revoke

#### org owner set

Transfer org ownership in your signed-in browser

`gregale org owner set --org <SLUG> --to <USER-ID>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--to <USER-ID>` | user ID of the new owner | required |

#### org owner grant

Make a member another owner in your signed-in browser

`gregale org owner grant --org <SLUG> --member <USER-ID>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--member <USER-ID>` | user ID of the member | required |

#### org owner revoke

Make an owner an admin in your signed-in browser

`gregale org owner revoke --org <SLUG> --member <USER-ID>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--member <USER-ID>` | user ID of the owner | required |

### org usage

Show seat usage

`gregale org usage --org <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

### org list

List orgs

`gregale org list [--all]`

| Flag | Meaning | |
|---|---|---|
| `--all` | include deleted organizations (their slugs are released 30 days after deletion) |  |

### org create

Create an org

`gregale org create [--slug <SLUG>] --name <TEXT> [<slug>]`

| Flag | Meaning | |
|---|---|---|
| `--slug <SLUG>` | org slug, or the first argument (lowercase alphanumeric + dashes) |  |
| `--name <TEXT>` | display name | required |

### org get

Show one org

`gregale org get <slug>`

### org activity

Show the global infrastructure timeline

`gregale org activity --org <SLUG> [--before <CURSOR>] [--cursor <CURSOR>] [--all] [--kind-prefix <PREFIX>] [--actor-type <TYPE>] [--app-id <UUID>] [--limit <N>]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--before <CURSOR>` | alias for --cursor |  |
| `--cursor <CURSOR>` | opaque continuation cursor |  |
| `--all` | walk every page |  |
| `--kind-prefix <PREFIX>` | filter by activity kind prefix |  |
| `--actor-type <TYPE>` | filter by actor category | one of `user` · `api_key` · `github` · `system` · `operator` |
| `--app-id <UUID>` | filter by application UUID |  |
| `--limit <N>` | page size (1..100) |  |

### org delete

Delete one org in your signed-in browser

`gregale org delete [--yes] <slug>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | accepted for compatibility; the browser page confirms (aliases: -q, --quiet) |  |

### org leave

Leave an org you are a member of

`gregale org leave [--yes] ORG_SLUG`

| Flag | Meaning | |
|---|---|---|
| `--yes` | leave without prompting |  |

The last owner adds another owner or transfers ownership first. Personal orgs cannot be left.

### org convert

Move everything to your personal account and delete the org

`gregale org convert --org <SLUG>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |

Only an org whose one member is you converts. Projects and apps move with their databases, domains, crons and secrets; the org&#39;s API keys are revoked and its subscription ends at the end of the period.

Refused, naming each, while the org holds apps another account created or databases and buckets bound to no app, or while your personal plan does not fit what moves.

### org me

Show current org membership

### org update

Update org metadata

`gregale org update --org <SLUG> [--name <TEXT>] [--plan <PLAN>]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | organization slug | required |
| `--name <TEXT>` | new display name (1..120 chars) |  |
| `--plan <PLAN>` | new plan | one of `free` · `hobby` · `pro` · `scale` |


## key

Manage your account&#39;s API keys

`gregale key [<subcommand>]`

### key grace-window

Read or update the rotation grace window

`gregale key grace-window [set] [--reset] [--days <N>]`

| Flag | Meaning | |
|---|---|---|
| `--reset` | clear the account override and use the plan default |  |
| `--days <N>` | new grace window in days (0 to 30) |  |

#### key grace-window set

Read or update the rotation grace window

`gregale key grace-window set [--reset] [--days <N>]`

| Flag | Meaning | |
|---|---|---|
| `--reset` | clear the account override and use the plan default |  |
| `--days <N>` | new grace window in days (0 to 30) |  |

### key list

List API keys

### key create

Mint a new API key

`gregale key create [--agent] [--scopes <SCOPE,...>] [--projects <SLUG,...>] [--approvals <LIST>] <label>`

| Flag | Meaning | |
|---|---|---|
| `--agent` | a key for a coding agent: adds the agent scope so risky requests ask a person and always-on cost is held to an agent budget (default scopes agent,apps:read,deploy:write) |  |
| `--scopes <SCOPE,...>` | comma-separated API key scopes; omit for full admin access |  |
| `--projects <SLUG,...>` | limit an agent key to these projects (comma-separated slugs) |  |
| `--approvals <LIST>` | kinds of action an agent key must have a person approve: delete, production, credentials, billing, undo, all or none (default: the account&#39;s, billing only unless changed) |  |

Examples:

```sh
gregale key create coding-agent --agent
gregale key create agent-runner --scopes runs:write
gregale key create ci-agent --scopes agent,deploy:write --projects api,web
gregale key create sandbox-agent --scopes agent,deploy:write --approvals none
```

### key delete

Revoke an API key

`gregale key delete <id>`

### key rotate

Rotate an API key

`gregale key rotate [--revoke-old] [--grace-days <N>] <key-id>`

| Flag | Meaning | |
|---|---|---|
| `--revoke-old` | revoke the old key now instead of after the grace window (use when the key leaked) |  |
| `--grace-days <N>` | days the old key keeps working, for this rotation only (0 to 30) |  |

Examples:

```sh
gregale key rotate 7f8c2a1e-6d3b-4c55-9a7e-0b1d2c3e4f5a
gregale key rotate 7f8c2a1e-6d3b-4c55-9a7e-0b1d2c3e4f5a --revoke-old
```


## billing

Manage plan, payment, usage, invoices and spend cap

`gregale billing [<subcommand>]`

Examples:

```sh
gregale billing export --month 2026-09 --out invoices.zip
gregale billing export --month 2026-09 --format csv --out invoices.csv
```

### billing plan

Change your subscription plan

`gregale billing plan [--yes] <plan>`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm a plan downgrade without prompting |  |

Examples:

```sh
gregale billing plan pro
```

Plans: free, hobby, pro and scale. Paid upgrades open the billing provider&#39;s checkout.

### billing usage

Show this month&#39;s usage, or daily, storage and summary views

`gregale billing usage [daily|storage|summary] [--month <YYYY-MM>]`

| Flag | Meaning | |
|---|---|---|
| `--month <YYYY-MM>` | month (YYYY-MM); default: current month |  |

#### billing usage daily

Per-day breakdown

`gregale billing usage daily [--day <YYYY-MM-DD>]`

| Flag | Meaning | |
|---|---|---|
| `--day <YYYY-MM-DD>` | day (YYYY-MM-DD); default: today UTC |  |

#### billing usage storage

Per-app storage bytes

`gregale billing usage storage [--day <YYYY-MM-DD>]`

| Flag | Meaning | |
|---|---|---|
| `--day <YYYY-MM-DD>` | day (YYYY-MM-DD); default: today UTC |  |

#### billing usage summary

Account roll-up

`gregale billing usage summary [--month <YYYY-MM>]`

| Flag | Meaning | |
|---|---|---|
| `--month <YYYY-MM>` | month (YYYY-MM); default: current month |  |

### billing invoices

List issued invoices

### billing spend-cap

Set the monthly spend cap for usage beyond your plan

`gregale billing spend-cap [--clear] <cents>`

| Flag | Meaning | |
|---|---|---|
| `--clear` | remove the cap (Free accounts only; a paid plan keeps one) |  |

A paid plan always keeps a cap, at most Hobby $75, Pro $200 or Scale $1,000; ask support for a higher one.

### billing egress-overage

Show or set billing for egress above the monthly allowance

`gregale billing egress-overage [get|set] [--org <SLUG>] [on|off]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | Use the election of an organization that owns its resources |  |

Examples:

```sh
gregale billing egress-overage
gregale billing egress-overage on
gregale billing egress-overage off --org acme
```

#### billing egress-overage get

Show or set billing for egress above the monthly allowance

`gregale billing egress-overage get [--org <SLUG>] [on|off]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | Use the election of an organization that owns its resources |  |

Examples:

```sh
gregale billing egress-overage get
gregale billing egress-overage get on
gregale billing egress-overage get off --org acme
```

#### billing egress-overage set

Show or set billing for egress above the monthly allowance

`gregale billing egress-overage set [--org <SLUG>] [on|off]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | Use the election of an organization that owns its resources |  |

Examples:

```sh
gregale billing egress-overage set
gregale billing egress-overage set on
gregale billing egress-overage set off --org acme
```

### billing payment-method

Show the card on file

`gregale billing payment-method [get] [--print] [--no-open]`

| Flag | Meaning | |
|---|---|---|
| `--print` | print the card summary and portal URL without opening a browser |  |
| `--no-open` | alias of --print |  |

#### billing payment-method get

Show the card on file

`gregale billing payment-method get [--print] [--no-open]`

| Flag | Meaning | |
|---|---|---|
| `--print` | print the card summary and portal URL without opening a browser |  |
| `--no-open` | alias of --print |  |

### billing portal

Open the active billing provider&#39;s portal

`gregale billing portal [open] [--print] [--no-open]`

| Flag | Meaning | |
|---|---|---|
| `--print` | print the portal URL without opening a browser |  |
| `--no-open` | alias of --print |  |

#### billing portal open

Open the active billing provider&#39;s portal

`gregale billing portal open [--print] [--no-open]`

| Flag | Meaning | |
|---|---|---|
| `--print` | print the portal URL without opening a browser |  |
| `--no-open` | alias of --print |  |

### billing retry

Retry failed payment when supported; Polar uses the portal

### billing cancel

Cancel the subscription at period end

`gregale billing cancel [--yes]`

| Flag | Meaning | |
|---|---|---|
| `--yes` | confirm the cancellation without prompting; required with --json or without a terminal |  |

### billing status

Show subscription status

### billing costs

Explain retained usage costs and source coverage

`gregale billing costs [--month <YYYY-MM>] [--org <SLUG>] [--by <project|creator|deployer>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--month <YYYY-MM>` | UTC usage month (defaults to current) |  |
| `--org <SLUG>` | Read the costs of an organization that owns its resources |  |
| `--by <project|creator|deployer>` | Group the costs by project, the member who created each app, or the member who deployed it |  |
| `--json` | Print the machine-readable cost report |  |

Examples:

```sh
gregale billing costs --month 2026-10 --json
gregale billing costs --org acme
gregale billing costs --org acme --by project
```

### billing forecast

Show usage cost forecasts and their availability

`gregale billing forecast [--month <YYYY-MM>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--month <YYYY-MM>` | UTC usage month (defaults to current) |  |
| `--json` | Print the machine-readable forecast |  |

Examples:

```sh
gregale billing forecast --json
```

### billing budgets

Manage monitored alerts, preview stopping and budget drafts

#### billing budgets list

List account budget policies and monitoring status

`gregale billing budgets list [--org <SLUG>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | Use the budgets of an organization that owns its resources |  |
| `--json` | Print JSON |  |

Examples:

```sh
gregale billing budgets list --org acme
```

#### billing budgets get

Read a budget, including a deletion tombstone

`gregale billing budgets get [--org <SLUG>] [--json] ID`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | Use the budgets of an organization that owns its resources |  |
| `--json` | Print JSON |  |

#### billing budgets create

Save a draft or activate monitored alerts or preview stopping

`gregale billing budgets create [--file <PATH>] [--org <SLUG>] [--key <KEY>] [--json]`

| Flag | Meaning | |
|---|---|---|
| `--file <PATH>` | Budget spec JSON file (required) |  |
| `--org <SLUG>` | Use the budgets of an organization that owns its resources |  |
| `--key <KEY>` | Stable operation key for retries |  |
| `--json` | Print JSON |  |

Examples:

```sh
gregale billing budgets create --file budget.json --key previews-october --json
```

#### billing budgets update

Replace a budget policy at its expected revision

`gregale billing budgets update [--file <PATH>] [--expected-revision <N>] [--org <SLUG>] [--key <KEY>] [--json] ID`

| Flag | Meaning | |
|---|---|---|
| `--file <PATH>` | Budget spec JSON file (required) |  |
| `--expected-revision <N>` | Current revision (required) |  |
| `--org <SLUG>` | Use the budgets of an organization that owns its resources |  |
| `--key <KEY>` | Stable operation key for retries |  |
| `--json` | Print JSON |  |

#### billing budgets delete

Tombstone a policy and retain its audit

`gregale billing budgets delete [--expected-revision <N>] [--org <SLUG>] [--key <KEY>] [--json] ID`

| Flag | Meaning | |
|---|---|---|
| `--expected-revision <N>` | Current revision (required) |  |
| `--org <SLUG>` | Use the budgets of an organization that owns its resources |  |
| `--key <KEY>` | Stable operation key for retries |  |
| `--json` | Print JSON |  |

#### billing budgets history

Page through immutable policy revisions

`gregale billing budgets history [--after-revision <N>] [--limit <N>] [--org <SLUG>] [--json] ID`

| Flag | Meaning | |
|---|---|---|
| `--after-revision <N>` | Continue after this revision |  |
| `--limit <N>` | Page size (1..100) |  |
| `--org <SLUG>` | Use the budgets of an organization that owns its resources |  |
| `--json` | Print JSON |  |

#### billing budgets channels

Show or replace the notification channels a budget&#39;s alerts also go to

`gregale billing budgets channels [--set <ID,ID>] [--clear] [--json] ID`

| Flag | Meaning | |
|---|---|---|
| `--set <ID,ID>` | Replace with these comma-separated channel IDs |  |
| `--clear` | Remove every channel; alerts go to the account email only |  |
| `--json` | Print JSON |  |

Examples:

```sh
gregale billing budgets channels BUDGET_ID
gregale billing budgets channels --set CHANNEL_ID,CHANNEL_ID BUDGET_ID
```

### billing export

Export a partial FOCUS 1.4 invoice projection

`gregale billing export [--month <YYYY-MM>] [--format <FORMAT>] [--out <PATH>]`

| Flag | Meaning | |
|---|---|---|
| `--month <YYYY-MM>` | invoice period-end month (required) |  |
| `--format <FORMAT>` | export encoding (default zip with CSV and metadata) | one of `zip` · `csv` · `metadata` |
| `--out <PATH>` | new output file (required for zip); - writes stdout |  |


## feature

See Gregale features and join early access

`gregale feature [<subcommand>]`

### feature list

Show feature maturity, plan availability and early access

`gregale feature list [--early-access] [--org <SLUG>]`

| Flag | Meaning | |
|---|---|---|
| `--early-access` | list only early-access features you can join or have joined |  |
| `--org <SLUG>` | with --early-access, list the organization&#39;s early access |  |

Examples:

```sh
gregale feature list
gregale feature list --early-access
gregale feature list --early-access --org acme
```

Signed in, the list ends with early-access features you can join or have joined; join one with `gregale feature join &lt;key&gt;`.

### feature join

Join a preview

`gregale feature join [--org <SLUG>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | act for this organization (owner or admin to join or leave) |  |

Examples:

```sh
gregale feature join change_timeline
gregale feature join change_timeline --org acme
```

### feature leave

Leave a preview

`gregale feature leave [--org <SLUG>] <key>`

| Flag | Meaning | |
|---|---|---|
| `--org <SLUG>` | act for this organization (owner or admin to join or leave) |  |


## config

Manage local CLI settings, profiles and presets

`gregale config [<subcommand>]`
Examples:

```sh
gregale config
gregale config list
gregale config --help
```

### config profile

Manage named connections to Gregale and their credentials

Examples:

```sh
gregale config profile
gregale config profile list
gregale config profile --help
```

#### config profile create

Add a connection without changing the active profile

`gregale config profile create <name> <api-url>`

#### config profile list

List connections and the active profile

`gregale config profile list`

#### config profile check

Verify the selected API connection and account identity

`gregale config profile check [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--timeout <DURATION>` | maximum request duration (default 10s) |  |

Examples:

```sh
gregale config profile check
gregale --profile staging profile check --timeout 5s --json
```

#### config profile use

Select the default connection or choose and check one interactively

`gregale config profile use [--interactive] [--timeout <DURATION>] [<name>]`

| Flag | Meaning | |
|---|---|---|
| `--interactive` | choose a saved connection, check its identity, and confirm switching |  |
| `--timeout <DURATION>` | interactive connection check deadline (default 10s) |  |

Examples:

```sh
gregale config profile use staging
gregale config profile use --interactive
```

#### config profile delete

Remove an inactive connection and its credentials

`gregale config profile delete <name>`

### config preset

List or manage local target presets

Examples:

```sh
gregale config preset
gregale config preset list
gregale config preset --help
```

#### config preset create

Save current linked targets as a named local preset

`gregale config preset create [--replace] <name>`

| Flag | Meaning | |
|---|---|---|
| `--replace` | explicitly replace an existing preset |  |

#### config preset apply

Validate and apply a preset for the currently linked project

`gregale config preset apply [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | validate and preview without saving linked defaults |  |

#### config preset copy

Copy a local preset without changing the active context

`gregale config preset copy <source-name> <new-name>`

Examples:

```sh
gregale config preset copy staging staging-eu
```

#### config preset rename

Rename a local preset while preserving its targets and active context

`gregale config preset rename <old-name> <new-name>`

Examples:

```sh
gregale config preset rename staging staging-eu
```

#### config preset update

Change selected preset targets without changing active context

`gregale config preset update [--app <SLUG>] [--env <SLUG>] [--clear-app] [--clear-environment] [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--app <SLUG>` | validate and replace only the preset app |  |
| `--env <SLUG>` | validate and replace only the preset environment (also --environment) |  |
| `--clear-app` | remove only the preset app |  |
| `--clear-environment` | remove only the preset environment |  |
| `--dry-run` | validate and preview without saving the preset |  |

#### config preset list

List preset targets and their source file

`gregale config preset list`

#### config preset get

Show one saved target preset

`gregale config preset get <name>`

#### config preset delete

Remove a local preset without changing linked targets

`gregale config preset delete [--dry-run] <name>`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | preview targets and source path without deleting |  |

Examples:

```sh
gregale config preset delete staging --dry-run
```

### config upload-cache

Inspect or clear saved state for resumable source uploads

#### config upload-cache prune

Remove stale and excess state safely

`gregale config upload-cache prune [--older-than <D>] [--max-entries <N>] [--dry-run]`

| Flag | Meaning | |
|---|---|---|
| `--older-than <D>` | maximum recovery-state age |  |
| `--max-entries <N>` | maximum recovery records to retain |  |
| `--dry-run` | show actions without deleting files |  |

#### config upload-cache list

List resumable, stale, and orphaned cache entries

`gregale config upload-cache list`

### config context

get · set

#### config context get

Show linked targets, configuration sources, and missing defaults

`gregale config context get [--local-config] [--problems-only] [--check] [--verify] [--timeout <DURATION>]`

| Flag | Meaning | |
|---|---|---|
| `--local-config` | offline project-root summary of preferences, required names, presets, and recovery records; invalid files fail |  |
| `--problems-only` | show only invalid local files, broken references, and recovery issues; requires --local-config |  |
| `--check` | fail when a linked project or default app is missing; does not verify remote resources |  |
| `--verify` | read authenticated account and verify configured linked project/app/environment |  |
| `--timeout <DURATION>` | overall verification deadline (default 10s; requires --verify) |  |

Examples:

```sh
gregale config context get
gregale config context get --check --json
gregale config context get --local-config
```

#### config context set

Update selected linked defaults while preserving omitted settings

`gregale config context set [--dry-run] [--app <SLUG>] [--env <SLUG>] [--clear-app] [--clear-environment]`

| Flag | Meaning | |
|---|---|---|
| `--dry-run` | validate and display proposed defaults without saving |  |
| `--app <SLUG>` | validate and replace the default app in the linked project |  |
| `--env <SLUG>` | validate and replace the default project environment (also --environment) |  |
| `--clear-app` | remove only the default app locally |  |
| `--clear-environment` | remove only the default environment locally |  |

Examples:

```sh
gregale config context set --env staging
gregale config context set --app payments-api
gregale config context set --clear-environment
```

### config get

Show one effective setting

`gregale config get <api-base|json>`

### config set

Persist one non-secret setting

`gregale config set <api-base|json> <value>`

### config list

Show all effective settings

### config explain

Show where a CLI target or project setting comes from

`gregale config explain <key>`

Examples:

```sh
gregale config explain app
gregale config explain services.api.visibility
```

Keys: project, app, environment, service_policy, services.&lt;name&gt;.service_policy, services.&lt;name&gt;.visibility, services.&lt;name&gt;.depends_on, api-base, json.

Lists every layer in precedence order (flag, .gregale/project.json, gregale.yaml `project:`, Compose x-gregale-*, .gregale/project.yaml) and marks the one that wins.

Runs locally; nothing is uploaded.

