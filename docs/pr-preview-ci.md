# Wait for a PR preview in CI

End-to-end tests against a pull-request preview should start only once the
preview runs the pull request's current head. A CI job can read the preview's
status without a stored key, by exchanging its GitHub OIDC token for a
read-only bearer.

## Read the preview's status

`GET /v1/preview/{root-preview-slug}/environment` returns the per-PR result
to a deployment-read credential:

- the recorded head SHA (`commit_sha`);
- the aggregate `phase` and readiness;
- each expected workload's latest preview deployment for that SHA.

A missing or failed sibling cannot produce `ready: true`; a closed PR reports
`phase: closed` and `ready: false`. The endpoint returns 404 for developer
previews and legacy PR previews with no recorded set. The CLI's `preview get`
and `preview wait` use the recorded set when available and fall back to
app-level status for those older previews.

## Wait in GitHub Actions without a stored key

With `permissions: id-token: write`, exchange the job's GitHub OIDC token for a
preview-read bearer of the production app, then poll the environment until it
is live at the pull request's head. Compare `commit_sha` with that head: a
push starts CI before the preview records the new commit, and until then the
phase is the previous head's.

```bash
HEAD_SHA=${{ github.event.pull_request.head.sha }}
BEARER=$(curl -sf -X POST https://api.gregale.dev/v1/auth/oidc/exchange \
  -H 'Content-Type: application/json' \
  -d "{\"provider\":\"github\",\"token\":\"$OIDC_TOKEN\",\"aud\":\"gregale\",\"app\":\"shop-api\",\"capability\":\"preview-read\"}" \
  | jq -r .bearer)
for _ in $(seq 90); do
  status=$(curl -sf -H "Authorization: Bearer $BEARER" \
    "https://api.gregale.dev/v1/preview/pr-$PR_NUMBER-shop-api/environment")
  [ "$(jq -r .phase <<<"$status")" = closed ] && { echo "$status"; exit 1; }
  if [ "$(jq -r .commit_sha <<<"$status")" = "$HEAD_SHA" ]; then
    case "$(jq -r .phase <<<"$status")" in
      live) exit 0 ;;
      failed) echo "$status"; exit 1 ;;
    esac
  fi
  sleep 10
done
exit 1
```

## Or wait with the CLI

`gregale preview wait` reads the same routes, so the bearer (as
`GREGALE_TOKEN`) or an app-bound deploy token is enough. Pass `--commit
"$HEAD_SHA"` so it waits for that head rather than returning the previous
one's result:

```bash
GREGALE_TOKEN=$BEARER gregale preview wait "pr-$PR_NUMBER-shop-api" --commit "$HEAD_SHA" --timeout 15m
```

## Which credential to use

The OIDC bearer reads only the status of that app's previews, from any branch
or pull request run. A per-app deploy token can read its app's previews too,
but do not store one where pull request workflows can read it: it deploys.

To check the preview's response as well as its readiness, use the
`preview-verify` capability instead; see
[Verify a PR preview's response](pr-preview-verify.md).

## Related

- [PR preview status on GitHub](pr-preview-github-status.md)
- [Deploy from GitHub Actions or after CI passes](github-deploy-after-ci.md)
- [PR preview environments](preview-environments.md#wait-for-the-preview-in-ci)
