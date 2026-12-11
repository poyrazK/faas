# Random numbers and unique IDs after a snapshot restore

A scaled-to-zero app wakes from a snapshot of its running process. Anything
it held in memory comes back exactly as it was, including the state of random
number generators. If two instances restore from one snapshot, a generator
that is not reseeded hands both the same "random" values.

Gregale reseeds what it can before a woken instance serves traffic. This
guide lists what is covered and what you need to handle.

## Always safe

The guest kernel is reseeded on every wake, so anything that reads the kernel
on each call is safe:

- `/dev/urandom` and `getrandom(2)`
- Go `crypto/rand`
- Python `secrets`, `os.urandom` and `uuid.uuid4`
- Node `crypto.webcrypto`
- Java's default `SecureRandom`

Use these for tokens, keys, nonces and IDs.

## Reseeded by Gregale

| Runtime | What Gregale reseeds |
|---|---|
| Node | `crypto` and the OpenSSL state behind TLS, `crypto.randomUUID`, `crypto.randomInt`, `Math.random` |
| Python | `random`, `ssl`, and numpy's global `numpy.random` functions |
| Java 16 and newer | `Math.random`, `ThreadLocalRandom`, `SplittableRandom`, and the seed a `new Random()` draws from |
| ID libraries | npm `uuid` (its random pool and v1, v6 and v7 state), `nanoid` and `bson` `ObjectId` in Node; `bson` `ObjectId` in Python |

If a process cannot confirm the reseed, the instance cold-boots instead of
waking from the snapshot.

For Java, Gregale adds a small agent to `JAVA_TOOL_OPTIONS`, so every JVM
prints `Picked up JAVA_TOOL_OPTIONS: …` on stderr when it starts. A JVM built
with `jlink` needs the `java.instrument` module to load the agent. Without
it, Gregale leaves the agent out and warns on each wake; add
`--add-modules java.instrument` to your `jlink` command.

## Go programs

Go cannot be reseeded from outside the program. Use `crypto/rand` for
anything that must be unique. To reseed generators your program owns, import
`github.com/gregale-dev/gregale-go/reseed` and register a callback with
`reseed.OnRestore`. Gregale runs it after each restore, before the instance
serves traffic.

## What you need to handle

Reseed these yourself, or don't keep them across a snapshot:

- **Global generators Gregale cannot reach:** Go `math/rand` and
  `math/rand/v2` global functions, Ruby `Random`, PHP `mt_rand`. Two restores
  of one snapshot return the same Go values.
- **Generator objects your code created before the snapshot:** a Java
  `Random`, a `SecureRandom` you seeded yourself or created as `SHA1PRNG`,
  Python `random.Random()`, `numpy.random.default_rng()`.
- **Values drawn once at startup:** a secret, a nonce or an instance ID is
  the same in every instance restored from that snapshot. Draw them per
  request or per use.
- **Processes the reseed does not reach:** `Math.random` in Node worker
  threads; Bun and Deno; Python started with `-S`, `-E` or `-I`; any process
  started with a cleared environment; sidecars with their own root
  filesystem; JVMs older than Java 16.
- **Bundled OpenSSL copies** inside Python packages, such as
  `psycopg2-binary` and `cryptography` wheels. The reseed reaches only the
  standard library's `ssl`.
- **Other ID libraries with a random pool or per-process state.** Copies
  bundled into one file by esbuild or webpack, ES modules on Node older than
  22.15, and Go libraries are not reset. Go `rs/xid`, the MongoDB Go driver's
  `ObjectID` and the OpenTelemetry Go SDK's trace IDs repeat.

Gregale logs a warning on each wake when it finds a process it cannot reseed,
or a Go program that does not import the `reseed` package.

## Identify the serving instance

Don't generate an instance ID at startup. Read it per request from the
`X-Faas-Instance-Id` header or, outside a request, from the file named by
`FAAS_INSTANCE_IDENTITY_FILE`, which Gregale rewrites on every wake.

## Turning the reseed off

`GREGALE_RESTORE_RESEED=off` in the app's environment turns off the Node,
Python and Java reseed. Only do that for an app that never generates tokens,
keys, nonces or identifiers.

## Related

- [How a container runs on Gregale](container-runtime.md)
- [How scaling to zero works](cold-wake.md)
- [Container compatibility](container-compatibility.md#randomness-after-a-snapshot-restore)
