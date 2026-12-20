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
