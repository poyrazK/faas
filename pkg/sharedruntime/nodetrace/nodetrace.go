// Package nodetrace holds the bundled dependency trace the builder runs in
// Node builds (ADR-20261130205742): trace.js with @vercel/nft, bundled by
// `make node-trace-bundle` into trace.cjs. Only builderd imports it; the
// build manifest carries the script into the builder VM, so guest-init,
// which every app layer holds, does not grow by it.
package nodetrace

import _ "embed"

// Script is trace.cjs. Its first line records the SHA-256 of the lockfile
// and trace.js it was built from.
//
//go:embed trace.cjs
var Script string
