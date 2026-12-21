# ADR-20261218222848: First Git deploy for every inferred HTTP framework

- Status: Proposed (dark behind the `first_git_frameworks` platform flag)
- Date: 2026-12-18
- Related: #8789 (resumable first Git deploy), #8960 (resume and promote),
  `docs/pr-preview-create.md`

## Context

First Git deploy (`gregale start <repo>`, `gregale resume`, `gregale
promote`, and the `gregale_*_first_git_preview` MCP tools) reviews a GitHub
repository or pull request, deploys a private preview, verifies its exact
response, then stages production at 0% traffic and activates it. Only
FastAPI workloads can use it.

The FastAPI limit lives in one place: the plan step
(`describeFirstGitPreviewSource` and `frameworkprofile.DiscoverFastAPIInTarball`).
Build, verification, staging and activation already go through the
framework-agnostic source-ref deploy. `pkg/frameworkprofile` already infers
start commands for Django, Flask, Express, Hono, Fastify, NestJS, Node with a
start script, and Go (net/http, Gin), and its health-route inference is
language-agnostic.

## Decision

1. **Frameworks.** The plan accepts every framework whose start command the
   profile infers: FastAPI, Django, Flask, Express, Hono, Fastify, NestJS,
   Node, Go net/http and Gin (`frameworkprofile.IsServerFramework`).
   Dockerfile (`oci`) repositories and undetected trees stay out: their
   command is not inferred.
2. **Guessed entrypoints are refused, with the fix.** A workload whose start
   command is a fallback guess (`entrypoint_guess`) or missing
   (`missing_start_command`) is not planned. The validation error names
   where to declare the command for that language: `hosting.start` in
   gregale.yaml, a Procfile web line, or `scripts.start` in package.json.
3. **Monorepos list their candidates.** With no `source_root` and more than
   one confident workload, the plan refuses with a validation problem whose
   `workload_candidates` lists each root, framework and start command, so the
   CLI or an agent can ask the user and re-plan with `source_root`.
   Dependency and VCS trees (`node_modules`, `vendor`, `.git`, virtualenvs)
   are never candidates.
4. **Rollout.** The wider set is dark behind `first_git_frameworks`, decided
   by account and plan. Off, the plan accepts FastAPI only, exactly as
   before. After release, a production journey runs per framework family
   (Python, Node, Go); then the flag turns on for everyone.

## Consequences

- No change to build, verification, staging, activation or tracking: they
  already deploy whatever the plan selected.
- The plan request's `source_root` now describes an app directory, not a
  FastAPI directory.
- Agents gain a structured way to resolve a monorepo instead of parsing an
  error string.
- Wrong-but-confident inference (for example a Node start script that does
  not listen on `$PORT`) is still caught by the private verification GET
  before anything reaches production.

## Amendment 1 (2026-12-19): a reviewed, pinned start command

Decision 2 refused a guessed entrypoint and named the file to change. That
still left a commit to the repository as the last manual step of a first
deploy. Now:

1. **The refusal asks for a command.** When the framework is supported but
   its start command is missing or only guessed, the problem sets
   `start_command_required` and, when there is a guess,
   `suggested_start_command`. The detail still names the gregale.yaml,
   Procfile or package.json fix for those who prefer to commit it.
2. **The plan accepts `start_command`.** It is one line of at most 2048
   characters (the `hosting.start` rule). It is accepted only for a workload
   whose own command is missing or guessed: a repository that declares or
   confidently infers its command is never overridden
   (`omit start_command`). The review shows it with `start_command_pinned`.
3. **It becomes the app's start command.** The signed operation carries the
   pin, and apply writes it to the parent app's `start_command`, which imaged
   already enforces for every build. Previews inherit it from the parent (and
   the preview drift check already compares it); production staging and
   later Git pushes deploy the same app, so they run the same command.
4. **An existing app keeps its command.** A later plan for the same app
   reuses its pinned command without asking again. A different pin, or a pin
   for an app created without one, is refused: production may already run
   that app, so its command changes only through gregale.yaml.
5. **Surfaces.** `gregale start` asks to confirm the guess or type another;
   non-interactive runs and `gregale preview first run` print the exact
   `--start-command` re-plan. The MCP plan tool returns the two fields with
   a `replan` recovery that reuses the original inputs.

The verification GET on the private preview still gates production: a wrong
confirmed command fails there, never in production.
