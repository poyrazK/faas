# Gregale preview verification Action

`gregale github setup shop-api --repo OWNER/REPO --verify-preview /healthz`
generates a workflow with this Action pinned to an immutable source commit.
Use the `pull_request` event and give the verification job
`permissions: {id-token: write}`. The job requires a connected Gregale
GitHub App and app-mode PR previews. It runs the pinned Action directly
without checking out the PR's source.

The Action exchanges GitHub OIDC for a preview-read bearer while waiting and
a PR-bound preview-verify bearer for the application check. It pins the
event's PR head SHA and the ready deployment ID. HTTP 2xx succeeds. The job
fails for an application error, a timeout, or a replaced target. The summary
includes the checked commit, HTTP status, and the signed-in review link for
the exact verified deployment.

The required input is `app`, the parent app slug. Set `path` to an
app-relative GET route such as `/healthz`. The default wait is 900 seconds.
Outputs include `status`, `commit-sha`, `deployment-id`, `http-status`,
`preview-url`, `review-url`, and `deployment-url` as available. The PR preview
URL follows new pushes. The review URL keeps its deployment identity.
