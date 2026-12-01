#!/usr/bin/env bash
# Exercise a signed PUT/GET and a multipart session across a pilot replica withdrawal.
set -euo pipefail
umask 077

phase="${1:-}"
case "$phase" in
  seed|withdrawn|recovered|cleanup) ;;
  *) echo 'Usage: failover.sh seed|withdrawn|recovered|cleanup' >&2; exit 2 ;;
esac
: "${S3_ENDPOINT:?set the HTTPS s3-pilot endpoint}"
: "${S3_BUCKET:?set the disposable Gregale test bucket}"
: "${S3_ACCESS_KEY_ID:?set a test bucket read-write S3 access key}"
: "${S3_SECRET_ACCESS_KEY:?set its secret}"
: "${S3_FAILOVER_DIR:?set a new private fixture directory for seed}"
if [[ ! "$S3_ENDPOINT" =~ ^https://s3-pilot\.[a-z0-9.-]+$ ]]; then
  echo 'Use an s3-pilot hostname.' >&2
  exit 2
fi

command -v aws >/dev/null
command -v jq >/dev/null
command -v openssl >/dev/null
export AWS_ACCESS_KEY_ID="$S3_ACCESS_KEY_ID" AWS_SECRET_ACCESS_KEY="$S3_SECRET_ACCESS_KEY"
unset AWS_SESSION_TOKEN AWS_SECURITY_TOKEN
export AWS_EC2_METADATA_DISABLED=true AWS_PAGER="" AWS_MAX_ATTEMPTS=1
export AWS_REQUEST_CHECKSUM_CALCULATION=when_required AWS_RESPONSE_CHECKSUM_VALIDATION=when_required
export AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=true

if [[ "$phase" == seed ]]; then
  mkdir -m 700 -- "$S3_FAILOVER_DIR"
  printf 'failover/%s\n' "$(openssl rand -hex 12)" >"$S3_FAILOVER_DIR/prefix"
  printf '%s\n%s\n' "$S3_ENDPOINT" "$S3_BUCKET" >"$S3_FAILOVER_DIR/target"
  cat >"$S3_FAILOVER_DIR/aws-config" <<'CONFIG'
[default]
s3 =
    addressing_style = path
CONFIG
fi
if [[ "$(cat "$S3_FAILOVER_DIR/target")" != "$S3_ENDPOINT"$'\n'"$S3_BUCKET" ]]; then
  echo 'The endpoint or bucket differs from the seeded fixture.' >&2
  exit 2
fi
prefix="$(cat "$S3_FAILOVER_DIR/prefix")"
[[ "$prefix" =~ ^failover/[a-f0-9]{24}$ ]]
export AWS_CONFIG_FILE="$S3_FAILOVER_DIR/aws-config" AWS_PROFILE=default
upload_id_file="$S3_FAILOVER_DIR/upload-id"
upload_key="$prefix/multipart"
work="$(mktemp -d "${TMPDIR:-/tmp}/gregale-s3-failover.XXXXXX")"
trap 'rm -rf -- "$work"' EXIT

s3() {
  aws --endpoint-url "$S3_ENDPOINT" --region "${S3_REGION:-us-east-1}"     --cli-connect-timeout 5 --cli-read-timeout 15 --output json s3api "$@" --bucket "$S3_BUCKET"
}

timed_get() {
  local key="$1" expected="$2" started
  started="$(date +%s)"
  s3 get-object --key "$key" "$work/download" >/dev/null
  cmp "$expected" "$work/download"
  printf '%s get %s seconds=%s\n' "$phase" "$key" "$(( $(date +%s) - started ))"
}

write_probe() {
  local key="$1"
  printf 'signed PUT %s\n' "$phase" >"$work/put"
  s3 put-object --key "$key" --body "$work/put" >/dev/null
  timed_get "$key" "$work/put"
}

case "$phase" in
  seed)
    write_probe "$prefix/seed"
    dd if=/dev/zero of="$S3_FAILOVER_DIR/part-one" bs=1048576 count=5 2>/dev/null
    printf 'multipart crossed a gateway withdrawal\n' >"$S3_FAILOVER_DIR/part-two"
    s3 create-multipart-upload --key "$upload_key" | jq -er '.UploadId | select(type == "string" and length > 0)' >"$upload_id_file"
    upload_id="$(cat "$upload_id_file")"
    s3 upload-part --key "$upload_key" --upload-id "$upload_id" --part-number 1 --body "$S3_FAILOVER_DIR/part-one" |
      jq -er '.ETag | select(type == "string" and length > 0)' >"$S3_FAILOVER_DIR/etag-one"
    ;;
  withdrawn)
    write_probe "$prefix/withdrawn"
    upload_id="$(cat "$upload_id_file")"
    etag_one="$(cat "$S3_FAILOVER_DIR/etag-one")"
    s3 list-parts --key "$upload_key" --upload-id "$upload_id" |
      jq -e --arg etag "$etag_one" '.Parts[] | select(.PartNumber == 1 and .ETag == $etag)' >/dev/null
    etag_two="$(s3 upload-part --key "$upload_key" --upload-id "$upload_id" --part-number 2 --body "$S3_FAILOVER_DIR/part-two" |
      jq -er '.ETag | select(type == "string" and length > 0)')"
    jq -n --arg one "$etag_one" --arg two "$etag_two" '{Parts:[{PartNumber:1,ETag:$one},{PartNumber:2,ETag:$two}]}' >"$work/parts"
    s3 complete-multipart-upload --key "$upload_key" --upload-id "$upload_id" --multipart-upload "file://$work/parts" >/dev/null
    cat "$S3_FAILOVER_DIR/part-one" "$S3_FAILOVER_DIR/part-two" >"$work/expected"
    timed_get "$upload_key" "$work/expected"
    ;;
  recovered)
    write_probe "$prefix/recovered"
    cat "$S3_FAILOVER_DIR/part-one" "$S3_FAILOVER_DIR/part-two" >"$work/expected"
    timed_get "$upload_key" "$work/expected"
    ;;
  cleanup)
    # The directory owns this uniformly random prefix only. Discover any
    # interrupted create by its exact key before deleting our probe objects.
    s3 list-multipart-uploads --prefix "$prefix/" >"$work/uploads"
    jq -r --arg key "$upload_key" '.Uploads[]? | select(.Key == $key) | .UploadId' "$work/uploads" >"$work/ids"
    while IFS= read -r upload_id; do
      s3 abort-multipart-upload --key "$upload_key" --upload-id "$upload_id" >/dev/null
    done <"$work/ids"
    for suffix in seed withdrawn recovered multipart; do
      s3 delete-object --key "$prefix/$suffix" >/dev/null
    done
    ;;
esac
printf '%s passed at %s\n' "$phase" "$(date -u +%FT%TZ)"
