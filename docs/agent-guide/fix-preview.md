# Fix a failed preview

Repair a failed HTTP check or supported npm build on a private GitHub PR preview and share proof from both releases.

- Prepare a separate checkout and reproduce the failed release:
    gregale preview checkout '<failed-release-url>' --path ../preview-repair --fetch --reproduce --json
- For an HTTP failure, edit the app and check the fix before pushing. For an npm build failure, use the returned check_fix_command:
    gregale dev --local --from-preview '<failed-release-url>' --path ../preview-repair --check-fix --json
- Commit the fix, review its PR submission, and run the returned apply_command:
    gregale preview submit-fix '<failed-release-url>' --path ../preview-repair --json
- Reopen the selected fix from the returned tracking_url:
    gregale preview track-fix '<tracking-url>' --json

Notes:
- Use the signed-in failed deployment or failed-request link. If the commit is missing locally, --fetch uses your local Git HTTPS credentials to fetch it from GitHub. For a blocked check, use resume_command to continue from the prepared checkout. Supply local test values with --env-file or in the shell.
- To find when a check first failed, use `gregale preview regression <preview> --failed-deployment <failed-id> --changes --json`.
- Local reproduction matches the recorded status, including a failure. The local fix check requires HTTP 2xx and the original verification contract. A contract change requires review.
- Gregale pins the first preview deployment of the selected fix commit. The tracking link works after the CLI exits and after the PR advances.
- Hosted MCP offers gregale_prepare_preview_fix_submission to hand off to the CLI. Pass tracking_url as fix_verification.review_url in gregale_get_preview to reopen the fix.
