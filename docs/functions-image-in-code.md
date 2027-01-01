# Add system packages to a function

A function runs on its runtime's base image. When your code needs a program or
a library that image does not have, such as `ffmpeg`, declare it beside the
code. `gregale deploy` builds the image; you write no Dockerfile.

## Declare the image

```js
// functions/thumbs/handler.js
export const config = {
  runtime: "node24",
  image: {
    packages: ["ffmpeg"],
    run: ["curl -fsSL https://example.com/model.bin -o /opt/model.bin"],
  },
};
```

```python
# functions/thumbs/handler.py
config = {"image": {"packages": ["ffmpeg"], "run": ["mkdir -p /opt/models"]}}
```

The same `image:` key works in a `functions:` entry of `gregale.yaml`:

```yaml
functions:
  - name: thumbs
    root: functions/thumbs
    image:
      packages: [ffmpeg]
```

- `packages` are installed first, at most 64.
- `run` is a list of shell commands, at most 32 of 4,096 bytes each. They run
  in order as root, before your code is copied in, so they cannot read it.

Put npm, pip and Go dependencies in your lockfile as before.

## Package names per runtime

| Runtime | Distribution | Example |
|---|---|---|
| `node24`, `python312` | Debian 13 | `libstdc++6` |
| `node22`, `go124-alpine` | Alpine | `libstdc++` |
| `python313` | Wolfi | `libstdc++` |

Pin a version with the distribution's own spelling: `name=version`. The
`go124` and `binary` runtimes have a minimal base that cannot be extended; use
`go124-alpine`, or a Dockerfile.

## Change or remove it

A deploy that changes `image` rebuilds the function; one that does not reuses
the built layer. Leaving `image` out keeps what the function has. Clear it with
an empty one: `image: {}`.

The packages count toward your plan's app layer limit. A name the distribution
does not have fails the build, and the deploy log shows the package manager's
message.

`gregale dev --local` runs functions on your own machine, so install the
packages there too.

## Related

- [Declare a function's settings in its handler file](functions-config-in-code.md)
- [Write a sandbox image in code](sandbox-images-in-code.md)
