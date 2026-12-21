# ADR-20261217120200 · Delegate jobs to hosted agent inbox apps

Proposed 2026-12-17. Extends [owner-reviewed hosted changes](20261216093500-hosted-agent-app-changes.md)
with existing native jobs.

## Decision

Native jobs belong to an account. The API operator grants exact personal
app and job UUID pairs with read or run access. Hosted job tools use the
invoking inbox app in the default environment. They expose status and
declared artifact metadata for the granted job. Native artifact downloads
retain their existing authorization checks.

Dispatch uses the existing owner approval workflow. Match the review to
the app, job configuration, task count and ordered input references.
Check the live grant again on resume. Check the job fingerprint and
app identity inside the transaction that queues the run, and use a
deterministic run ID derived from the approval. Replays read that run.

## Rollout

Set the grants consistently on the API hosts. Account-owned batch and
recurring jobs are eligible. GitOps-owned jobs and interactive image
runs keep their existing admission paths.
