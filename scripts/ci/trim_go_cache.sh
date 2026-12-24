#!/usr/bin/env bash
# trim_go_cache.sh — before ci-light saves a cache on main, delete the Go
# build and golangci-lint entries this job neither wrote nor read. Each main
# run restores the previous save, so untrimmed families only grow: on
# 2026-12-24 one reached 3.7 GB and the 10 GB repository budget evicted
# another (docs/adr/20261029121500-light-pull-request-ci.md, amendment 3).
#
# Go refreshes an entry's mtime on use, but only when it is over an hour old
# (cmd/go/internal/cache mtimeInterval; golangci-lint uses the same code), so
# the cutoff is the job's start (JOB_STARTED_AT, epoch seconds) less 61 minutes.
set -euo pipefail

: "${JOB_STARTED_AT:?epoch seconds at job start}"
minutes=$(( ($(date +%s) - JOB_STARTED_AT) / 60 + 61 ))
for dir in "${GO_BUILD_CACHE:-$HOME/.cache/go-build}" "${GOLANGCI_LINT_CACHE:-$HOME/.cache/golangci-lint}"; do
  [[ -d "$dir" ]] || continue
  before="$(du -sk "$dir" | cut -f1)"
  # Entries live in two-hex-digit directories; README and trim.txt stay.
  find "$dir" -mindepth 2 -type f -mmin +"$minutes" -delete
  echo "$dir: $((before / 1024)) MB -> $(($(du -sk "$dir" | cut -f1) / 1024)) MB"
done
