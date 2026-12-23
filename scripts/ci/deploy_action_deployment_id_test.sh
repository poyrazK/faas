#!/usr/bin/env bash
# The deploy Action reads the new deployment's id from the receipt that
# `gregale deploy --json --no-wait` prints. The API returns that id as a
# dashed UUID. The Action used to accept 32 bare hex characters only: it
# found nothing in a real receipt and, under `set -eo pipefail`, the step
# ended right after queuing the deployment, without a message.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL: $1" >&2; exit 1; }

uuid=0cb262a0-542b-4f7b-bbd7-1c702d8b4ac3
bare=0cb262a0542b4f7bbbd71c702d8b4ac3

# Pretty-printed like the CLI's output, with other id-like fields after the
# deployment id: the first "id" key is the one that counts.
receipt() { # id
    cat <<EOF
{
  "id": "$1",
  "app_id": "5f0c8f7e-6d1b-4e0a-9f43-0d2f6c1b7a90",
  "build_id": "9b1d2c3e-4f50-4a6b-8c7d-0e1f2a3b4c5d",
  "kind": "github",
  "status": "queued",
  "stage_state": {
    "id": "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
  },
  "session_id": "0123456789abcdef0123456789abcdef"
}
EOF
}

# 1. The parser on its own. Sourcing run.sh turns on `set -euo pipefail`,
#    so a parser that fails on a receipt without an id ends this script.
# shellcheck source=../../.github/actions/deploy/src/run.sh
source "$root/.github/actions/deploy/src/run.sh"

expect_id() { # name want json
    local got
    got="$(deployment_id_from_json "$3")" || fail "$1: parser returned a failure status"
    [ "$got" = "$2" ] || fail "$1: got '$got', want '$2'"
}

expect_id "dashed UUID" "$uuid" "$(receipt "$uuid")"
expect_id "32 bare hex characters" "$bare" "$(receipt "$bare")"
expect_id "upper-case UUID" "0CB262A0-542B-4F7B-BBD7-1C702D8B4AC3" "$(receipt 0CB262A0-542B-4F7B-BBD7-1C702D8B4AC3)"
expect_id "one-line JSON" "00000000-0000-0000-0000-000000000001" \
    '{"id": "00000000-0000-0000-0000-000000000001", "app_id": "app-action-ref-canary", "status": "queued"}'
expect_id "no spaces" "$uuid" "{\"id\":\"$uuid\",\"status\":\"queued\"}"
expect_id "no id at all" "" '{"status": "queued"}'
expect_id "an id that is not a UUID" "" '{"id": "not-a-deployment-id", "status": "queued"}'
expect_id "id-like values under other keys only" "" \
    "{\"app_id\": \"$uuid\", \"session_id\": \"$bare\", \"status\": \"queued\"}"
expect_id "a UUID with a group missing" "" '{"id": "0cb262a0-542b-4f7b-1c702d8b4ac3"}'

# 2. The whole deploy step against a stand-in CLI. run.sh expands empty
#    arrays under `set -u`, which bash older than 4.4 treats as an error
#    (macOS ships 3.2). GitHub's Linux runners have 5.x.
if ((BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4))); then
    echo "deploy Action deployment id: PASS (parser only; the full step needs bash 4.4 or newer, this is ${BASH_VERSION})"
    exit 0
fi

action="$tmp/action"
mkdir -p "$action/bin" "$action/src"
cp "$root"/.github/actions/deploy/src/*.sh "$action/src/"
echo v-test > "$action/src/version.txt"
cat > "$action/bin/gregale" <<'EOF'
#!/usr/bin/env bash
case " $* " in
*" deploy "*) cat "$STUB_RECEIPT" ;;
*) echo "unexpected stand-in CLI call: $*" >&2; exit 64 ;;
esac
EOF
chmod +x "$action/bin/gregale"

run_step() { # receipt-file
    : > "$tmp/output"
    env -i PATH="$PATH" HOME="$tmp" RUNNER_TEMP="$tmp" \
        ACTION_PATH="$action" GITHUB_OUTPUT="$tmp/output" \
        FAAS_TOKEN=not-a-real-key INPUT_APP=my-api INPUT_REPO=acme/api \
        INPUT_REF=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa INPUT_REF_EXPLICIT=true \
        INPUT_WAIT=false STUB_RECEIPT="$1" \
        bash "$action/src/run.sh" deploy
}

receipt "$uuid" > "$tmp/receipt.json"
run_step "$tmp/receipt.json" > "$tmp/stdout" 2> "$tmp/stderr" ||
    fail "the step failed on a receipt with a dashed UUID: $(cat "$tmp/stderr")"
grep -qx "deployment-id=$uuid" "$tmp/output" || fail "deployment-id output missing: $(cat "$tmp/output")"
grep -qx "url=https://api.gregale.dev/v1/apps/my-api/deployments/$uuid" "$tmp/output" ||
    fail "url output missing: $(cat "$tmp/output")"
grep -qx "status=queued" "$tmp/output" || fail "status output missing: $(cat "$tmp/output")"

# A receipt without an id must fail with a message, not end silently.
echo '{"status": "queued"}' > "$tmp/no-id.json"
if run_step "$tmp/no-id.json" > "$tmp/stdout" 2> "$tmp/stderr"; then
    fail "the step succeeded on a receipt without an id"
fi
grep -q '::error::could not extract deployment id' "$tmp/stderr" ||
    fail "no error message for a receipt without an id: $(cat "$tmp/stderr")"
if grep -q '^deployment-id=' "$tmp/output"; then
    fail "deployment-id was written for a receipt without an id"
fi
if grep -q 'not-a-real-key' "$tmp/output" "$tmp/stdout" "$tmp/stderr"; then
    fail "the API key reached the step's output"
fi

echo "deploy Action deployment id: PASS"
