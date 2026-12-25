# gregale

Use the [Gregale CLI](https://gregale.dev/docs/cli) to deploy and manage
apps that scale to zero on Firecracker microVMs.

```sh
npm install -g gregale@rc
gregale login
gregale deploy
```

Or without installing:

```sh
npx gregale@rc deploy
```

## What this package contains

No binary. This package is a small launcher; the compiled binary arrives
through one of four `optionalDependencies`, gated on `os` and `cpu` so npm
downloads only the one matching your machine:

| Platform | Package |
|---|---|
| macOS Apple Silicon | `@gregale/cli-darwin-arm64` |
| macOS Intel | `@gregale/cli-darwin-amd64` |
| Linux x86_64 | `@gregale/cli-linux-amd64` |
| Linux arm64 | `@gregale/cli-linux-arm64` |

If the launcher reports a missing platform package, optional dependencies
may have been skipped, or the platform version may not yet be public. Retry
the exact version printed by the launcher, or the current release candidate:

```sh
npm install -g --include=optional gregale@rc
```

**Windows is not supported yet.** The `os` field makes npm refuse the
install rather than leave you with a launcher that cannot find a binary.

## Release channels

`latest` tracks stable releases. Use `npm install -g gregale` after a stable
release publishes. Release candidates publish under
the `rc` tag:

```sh
npm install -g gregale@rc
```

## Other install methods

```sh
curl -fsSL https://get.gregale.dev | sh
```

Both channels install the same binary from the same signed GitHub Release.
Shell completion and man pages come from the binary itself —
`gregale completion --help` and `gregale man`.

## License

Proprietary. See `LICENSE`.
