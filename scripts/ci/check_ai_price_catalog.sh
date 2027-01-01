#!/usr/bin/env bash
# Regenerate the AI gateway's price files from LiteLLM's newest prices
# (ADR-994). A model released after pkg/outbound/aiprices/catalog.json was
# generated has no price, or its older sibling's, so the gateway refuses its
# calls under a cost cap (outbound_ai_model_unpriced) or counts them wrong.
# Models LiteLLM dropped keep their rows (--keep).
#
#   check_ai_price_catalog.sh [--write] [repo root]
#
# Without --write nothing in the tree changes: it says what a refresh would
# change and exits 0 for nothing, 1 for a difference. With --write it writes
# the four files and exits 0. Both exit 2 when LiteLLM cannot be fetched.
# LITELLM_PRICES_URL and LITELLM_COMMIT override the source (tests point them
# at a local file).
set -euo pipefail

write=
if [[ ${1:-} == --write ]]; then
  write=1
  shift
fi
root=${1:-$(git rev-parse --show-toplevel)}
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
mkdir "$scratch/download" "$scratch/out"

commit=${LITELLM_COMMIT:-}
if [[ -z $commit ]]; then
  if ! commit=$(curl -fsS --retry 3 --max-time 20 -H 'Accept: application/vnd.github.sha' \
    https://api.github.com/repos/BerriAI/litellm/commits/main); then
    echo "ai prices: cannot resolve LiteLLM's newest commit" >&2
    exit 2
  fi
fi
url=${LITELLM_PRICES_URL:-https://raw.githubusercontent.com/BerriAI/litellm/$commit/model_prices_and_context_window.json}
if ! curl -fsSL --retry 3 --max-time 60 -o "$scratch/download/prices.json" "$url"; then
  echo "ai prices: cannot fetch $url" >&2
  exit 2
fi

catalog="$root/pkg/outbound/aiprices"
for name in catalog max_output max_input long_context; do
  cp "$catalog/$name.json" "$scratch/out/$name.json"
done
python3 -I "$root/scripts/gen_ai_price_catalog.py" --keep \
  --input "$scratch/download/prices.json" --commit "$commit" --generated "$(date -u +%F)" \
  --output "$scratch/out/catalog.json" --max-output "$scratch/out/max_output.json" \
  --max-input "$scratch/out/max_input.json" --long-context "$scratch/out/long_context.json"

if [[ -n $write ]]; then
  cp "$scratch/out/"*.json "$catalog/"
  echo "ai prices: wrote $catalog from LiteLLM $commit"
  exit 0
fi
echo "ai prices: comparing with LiteLLM $commit"
python3 "$root/scripts/ci/ai_price_refresh.py" --compare "$catalog" "$scratch/out"
