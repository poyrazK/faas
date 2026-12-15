#!/bin/sh
set -eu

project=$(mktemp -d /workspace/sandbox-development.XXXXXX)
gregale-browser > "$project/browser.log" 2>&1 &
browser=$!
cleanup() {
    kill "$browser" 2>/dev/null || true
    wait "$browser" 2>/dev/null || true
    rm -rf -- "$project"
}
trap cleanup EXIT
if ! gregale-browser --wait 25; then
    cat "$project/browser.log" >&2
    exit 1
fi

cd "$project"
cat > package.json <<'JSON'
{"name":"sandbox-development-bench","version":"1.0.0","private":true,"scripts":{"install":"node-gyp rebuild --nodedir=/usr/local"}}
JSON
cat > binding.gyp <<'GYP'
{"targets":[{"target_name":"sandbox_bench","sources":["addon.cc"]}]}
GYP
cat > addon.cc <<'CPP'
#include <node_api.h>

NAPI_MODULE_INIT() {
    napi_value value;
    if (napi_create_int32(env, 42, &value) != napi_ok ||
        napi_set_named_property(env, exports, "value", value) != napi_ok) {
        return nullptr;
    }
    return exports;
}
CPP

# The Node image ships its own headers. Keep the workload deterministic and offline.
npm install --offline --no-audit --no-fund
node -e 'if (require("./build/Release/sandbox_bench.node").value !== 42) process.exit(1)'
gregale-browser --wait 5
