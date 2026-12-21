package main

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
)

func renderGithubSetupVerifiedProduction(app string) string {
	return fmt.Sprintf(`
  production-verified:
    name: Gregale verified production smoke
    if: ${{ github.event_name == 'deployment_status' && github.event.deployment_status.state == 'success' && github.event.deployment.task == '%s' && github.event.deployment.environment == '%s' }}
    runs-on: ubuntu-22.04
    timeout-minutes: 5
    permissions:
      contents: read
      id-token: write
    concurrency:
      group: gregale-production-verified-${{ github.event.deployment.id }}
      cancel-in-progress: false
    steps:
      - name: Validate the verification event
        id: verification
        env:
          APP: %s
          APPS_DOMAIN: %s
        run: |
          jq -e '
            (.deployment.payload | if type == "string" then fromjson else . end) as $p |
            .deployment.creator.type == "Bot" and
            (.deployment.creator.id | type == "number") and
            .deployment.creator.id == .deployment_status.creator.id and
            $p.gregale_commit_sha == .deployment.sha and
            ($p.gregale_commit_sha | test("^[a-f0-9]{40}$")) and
            ($p.gregale_deployment_id | test("^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$")) and
            ($p.gregale_verification_attempt_id | test("^[a-f0-9]{32}$")) and
            ($p.gregale_http_status | test("^2[0-9]{2}$")) and
            $p.gregale_event_id == ("gregale-production-verified:" + $p.gregale_deployment_id) and
            .deployment_status.description == ("Production verified (" + $p.gregale_event_id + ")") and
            .deployment_status.environment_url == $p.gregale_production_url
          ' "$GITHUB_EVENT_PATH" >/dev/null || exit 1
          url="$(jq -r '.deployment_status.environment_url' "$GITHUB_EVENT_PATH")"
          case "$url" in
            https://"$APP.$APPS_DOMAIN"/*|https://"$APP.gregale.app"/*|https://"$APP.gregale.dev"/*) ;;
            *) echo "Unexpected Gregale production URL" >&2; exit 1 ;;
          esac
          event_id="$(jq -r '.deployment.payload | if type == "string" then fromjson else . end | .gregale_event_id' "$GITHUB_EVENT_PATH")"
          printf 'event-id=%%s\n' "$event_id" >> "$GITHUB_OUTPUT"
      - name: Register the smoke attempt
        id: register
        env:
          APP: %s
          REPORT_URL: https://api.%s/v1/auth/oidc/exchange
        shell: bash
        run: |
          script="$(mktemp "$RUNNER_TEMP/gregale-production-smoke.XXXXXX")"
          cat > "$script" <<'GREGALE_REPORT'
          set -euo pipefail
          token="$(curl --fail --silent --show-error --max-time 10 \
            --header "Authorization: Bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
            -- "${ACTIONS_ID_TOKEN_REQUEST_URL}&audience=gregale" | jq -er '.value')"
          printf '::add-mask::%%s\n' "$token"
          request="$(mktemp "$RUNNER_TEMP/gregale-production-report.XXXXXX")"
          trap 'rm -f "$request"' EXIT
          jq -c --arg app "$APP" --arg token "$token" --arg status "$1" '
            .deployment as $d |
            ($d.payload | if type == "string" then fromjson else . end) as $p |
            {provider:"github", token:$token, aud:"gregale", app:$app, capability:"production-smoke",
             production_smoke:{deployment_id:$p.gregale_deployment_id, event_id:$p.gregale_event_id,
               verification_attempt_id:$p.gregale_verification_attempt_id, github_deployment_id:($d.id | tostring),
               status:$status}}
          ' "$GITHUB_EVENT_PATH" > "$request"
          curl --fail --silent --show-error --retry 5 --retry-all-errors \
            --retry-max-time 35 --max-time 10 --header 'Content-Type: application/json' --data-binary "@$request" -- "$REPORT_URL"
          GREGALE_REPORT
          bash "$script" running
          printf 'script=%%s\n' "$script" >> "$GITHUB_OUTPUT"
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7
        with:
          ref: ${{ github.event.deployment.sha }}
          persist-credentials: false
      - name: Smoke test production
        id: smoke
        env:
          PRODUCTION_URL: ${{ github.event.deployment_status.environment_url }}
          GREGALE_EVENT_ID: ${{ steps.verification.outputs.event-id }}
        run: |
          status="$(curl --globoff --proto '=https' --max-time 20 --silent --show-error --header 'Cache-Control: no-cache' \
            --output /dev/null --write-out '%%{http_code}' -- "$PRODUCTION_URL")" || exit 1
          case "$status" in
            2[0-9][0-9]) printf 'Production smoke returned HTTP %%s for event %%s\n' "$status" "$GREGALE_EVENT_ID" ;;
            *) printf 'Production smoke returned HTTP %%s for event %%s\n' "$status" "$GREGALE_EVENT_ID" >&2; exit 1 ;;
          esac
      - name: Report the smoke result
        if: ${{ always() && steps.register.outcome == 'success' }}
        env:
          APP: %s
          REPORT_URL: https://api.%s/v1/auth/oidc/exchange
          REPORT_SCRIPT: ${{ steps.register.outputs.script }}
          SMOKE_OUTCOME: ${{ steps.smoke.outcome }}
        run: |
          if [ "$SMOKE_OUTCOME" = success ]; then
            if bash "$REPORT_SCRIPT" passed; then
              exit 0
            fi
            bash "$REPORT_SCRIPT" failed
            exit 1
          fi
          bash "$REPORT_SCRIPT" failed
`, api.GitHubTaskProductionVerified, api.GitHubProductionVerifiedEnvironment(app), app, hostidentity.Configured().Apps,
		app, hostidentity.Configured().Platform, app, hostidentity.Configured().Platform)
}
