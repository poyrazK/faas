#!/usr/bin/env bash
# trim_go_cache.sh — before ci-light saves a cache on main, delete the Go
# build entries this job neither wrote nor read, and golangci-lint entries
# unused for three days. Each main
# run restores the previous save, so untrimmed families only grow: on
# 2026-12-24 one reached 3.7 GB and the 10 GB repository budget evicted
# another (docs/adr/20261029121500-light-pull-request-ci.md, amendment 3).
#
# Go refreshes an entry's mtime on use, but only when it is over an hour old
# (cmd/go/internal/cache mtimeInterval; golangci-lint uses the same code), so
# the build cutoff is the job's start (JOB_STARTED_AT, epoch seconds) less 61
# minutes. golangci-lint needs a longer one: a package whose issues are cached
# is not analysed, so its dependencies' facts look unused, yet the next change
# to that package needs them.
#
# Files up to 64 KB stay: they are a small part of the size, and some matter
# although a cached `go build` does not read them (`go vet` recompiles a
# package whose source-file list is gone).
set -euo pipefail

: "${JOB_STARTED_AT:?epoch seconds at job start}"
trim() { # DIR MINUTES
  local dir="$1" minutes="$2" before
  [[ -d "$dir" ]] || return 0
  before="$(du -sk "$dir" | cut -f1)"
  # Entries live in two-hex-digit directories; README and trim.txt stay.
  find "$dir" -mindepth 2 -type f -size +128 -mmin +"$minutes" -delete
  echo "$dir: $((before / 1024)) MB -> $(($(du -sk "$dir" | cut -f1) / 1024)) MB"
}

trim "${GO_BUILD_CACHE:-$HOME/.cache/go-build}" "$(( ($(date +%s) - JOB_STARTED_AT) / 60 + 61 ))"
trim "${GOLANGCI_LINT_CACHE:-$HOME/.cache/golangci-lint}" "$((3 * 24 * 60))"
