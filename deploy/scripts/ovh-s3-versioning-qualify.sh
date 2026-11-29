#!/usr/bin/env bash
# Check the native OVH version contract with the actual gateway S3 policy.
set -euo pipefail
umask 077

: "${OVH_S3_ENDPOINT:?set the OVH BHS S3 endpoint}"
: "${OVH_S3_ADMIN_PROFILE:?set the disposable project bucket-admin AWS CLI profile}"
: "${OVH_S3_GATEWAY_PROFILE:?set the disposable project gateway-policy AWS CLI profile}"
if [[ "$OVH_S3_ADMIN_PROFILE" == "$OVH_S3_GATEWAY_PROFILE" ]]; then
  echo 'Use separate bucket-admin and gateway profiles.' >&2
  exit 2
fi
case "$OVH_S3_ENDPOINT" in
  https://s3.bhs.io.cloud.ovh.net|https://s3.bhs.perf.cloud.ovh.net) ;;
  *) echo 'Expected the BHS S3 io or perf endpoint.' >&2; exit 2 ;;
esac
command -v aws >/dev/null
command -v jq >/dev/null
command -v openssl >/dev/null

# Explicit profiles and no ambient static credentials, so the policy test
# exercises the two principals the operator selected.
unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_SECURITY_TOKEN
export AWS_EC2_METADATA_DISABLED=true AWS_PAGER="" AWS_MAX_ATTEMPTS=1
export AWS_REQUEST_CHECKSUM_CALCULATION=when_required AWS_RESPONSE_CHECKSUM_VALIDATION=when_required
export AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=true
tmp="$(mktemp -d "${TMPDIR:-/tmp}/gregale-ovh-versioning.XXXXXX")"
bucket="gregale-s3-versioning-$(date -u +%Y%m%d%H%M%S)-$(openssl rand -hex 6)"
key=qualification/object
created=false
writes_started=false

s3() {
  local profile="$1"
  shift
  aws --profile "$profile" --endpoint-url "$OVH_S3_ENDPOINT" --region bhs     --cli-connect-timeout 10 --cli-read-timeout 30 --output json s3api "$@"
}

cleanup() {
  local result=$?
  trap - EXIT
  set +e
  if [[ "$created" == true ]]; then
    local failed=0
    if [[ "$writes_started" == true ]]; then
      if s3 "$OVH_S3_ADMIN_PROFILE" list-object-versions --bucket "$bucket" --prefix "$key" >"$tmp/cleanup.json" &&
        jq -r --arg key "$key" '[.Versions[]?, .DeleteMarkers[]?] | map(select(.Key == $key)) | .[].VersionId' "$tmp/cleanup.json" >"$tmp/versions"; then
        while IFS= read -r id; do
          s3 "$OVH_S3_ADMIN_PROFILE" delete-object --bucket "$bucket" --key "$key" --version-id "$id" >/dev/null || failed=1
        done <"$tmp/versions"
      else
        failed=1
      fi
    fi
    s3 "$OVH_S3_ADMIN_PROFILE" delete-bucket --bucket "$bucket" >/dev/null || failed=1
    if (( failed != 0 )); then
      printf 'Cleanup failed. Inspect the disposable bucket %s.\n' "$bucket" >&2
      result=1
    fi
  fi
  rm -rf -- "$tmp"
  if (( result == 0 )); then
    printf 'OVH BHS versioning passed with the gateway policy on %s.\n' "$OVH_S3_ENDPOINT"
  fi
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

s3 "$OVH_S3_ADMIN_PROFILE" create-bucket --bucket "$bucket" >/dev/null || {
  printf 'Bucket creation did not return success. If it committed, inspect %s.\n' "$bucket" >&2
  exit 1
}
created=true
s3 "$OVH_S3_GATEWAY_PROFILE" put-bucket-versioning --bucket "$bucket"   --versioning-configuration Status=Enabled >/dev/null
for attempt in {1..10}; do
  if s3 "$OVH_S3_GATEWAY_PROFILE" get-bucket-versioning --bucket "$bucket" | jq -e '.Status == "Enabled"' >/dev/null; then
    break
  fi
  [[ "$attempt" != 10 ]] || { echo 'Gateway did not observe Enabled versioning.' >&2; exit 1; }
  sleep 2
done

writes_started=true
printf 'first revision\n' >"$tmp/first"
printf 'second revision\n' >"$tmp/second"
first="$(s3 "$OVH_S3_GATEWAY_PROFILE" put-object --bucket "$bucket" --key "$key" --body "$tmp/first" | jq -er '.VersionId | select(type == "string" and length > 0 and . != "null")')"
second="$(s3 "$OVH_S3_GATEWAY_PROFILE" put-object --bucket "$bucket" --key "$key" --body "$tmp/second" | jq -er '.VersionId | select(type == "string" and length > 0 and . != "null")')"
[[ "$first" != "$second" ]]
marker="$(s3 "$OVH_S3_GATEWAY_PROFILE" delete-object --bucket "$bucket" --key "$key" | jq -er 'select(.DeleteMarker == true) | .VersionId | select(type == "string" and length > 0 and . != "null")')"
if s3 "$OVH_S3_GATEWAY_PROFILE" head-object --bucket "$bucket" --key "$key" >"$tmp/head" 2>"$tmp/head-error" ||
  ! grep -Eq '[(]404[)]|NoSuchKey|Not Found' "$tmp/head-error"; then
  echo 'The current object did not return the expected missing-object response.' >&2
  exit 1
fi

s3 "$OVH_S3_GATEWAY_PROFILE" list-object-versions --bucket "$bucket" --prefix "$key" |
  jq -e --arg first "$first" --arg second "$second" --arg marker "$marker" --arg key "$key" '
    ([.Versions[] | select(.Key == $key) | .VersionId] | sort) == ([$first, $second] | sort)
    and ([.DeleteMarkers[] | select(.Key == $key and .IsLatest) | .VersionId] == [$marker])' >/dev/null

s3 "$OVH_S3_GATEWAY_PROFILE" get-object --bucket "$bucket" --key "$key" --version-id "$first" "$tmp/download" >/dev/null
cmp "$tmp/first" "$tmp/download"
s3 "$OVH_S3_GATEWAY_PROFILE" delete-object --bucket "$bucket" --key "$key" --version-id "$marker" >/dev/null
s3 "$OVH_S3_GATEWAY_PROFILE" get-object --bucket "$bucket" --key "$key" "$tmp/download" >/dev/null
cmp "$tmp/second" "$tmp/download"
s3 "$OVH_S3_GATEWAY_PROFILE" delete-object --bucket "$bucket" --key "$key" --version-id "$first" >/dev/null
s3 "$OVH_S3_GATEWAY_PROFILE" list-object-versions --bucket "$bucket" --prefix "$key" |
  jq -e --arg second "$second" --arg key "$key" '
    ([.Versions[] | select(.Key == $key) | {VersionId, IsLatest}] == [{VersionId:$second, IsLatest:true}])
    and ((.DeleteMarkers // []) | length == 0)' >/dev/null
