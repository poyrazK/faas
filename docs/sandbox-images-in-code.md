# Write a sandbox image in code

Describe the image a sandbox starts from in the program that uses it. The
first `Sandbox.create` with that content builds it; later ones reuse it.

```python
from gregale_sandbox_e2b import Sandbox, Template

image = (
    Template()
    .from_python_image("3.13")
    .apt_install("ffmpeg")
    .pip_install(["pandas", "matplotlib"])
)
sbx = Sandbox.create(image)
```

```ts
import { Sandbox, Template } from '@gregale/sandbox-e2b';

const image = Template().fromPythonImage('3.13').aptInstall('ffmpeg').pipInstall(['pandas', 'matplotlib']);
const sbx = await Sandbox.create(image);
```

The first build takes as long as a Dockerfile build, usually minutes, and
`create` waits for it. A key that builds images needs the `deploy:write` scope;
one that only starts sessions from built images needs `sandboxes:write`.

## The steps

| Python | TypeScript | Does |
|---|---|---|
| `from_image`, `from_python_image`, `from_node_image`, `from_debian_image`, `from_ubuntu_image` | `fromImage`, `fromPythonImage`, … | Picks the base; `debian:13-slim` by default |
| `apt_install` | `aptInstall` | Installs Debian or Ubuntu packages, as root |
| `pip_install`, `npm_install` | `pipInstall`, `npmInstall` | Installs language packages |
| `run_cmd` | `runCmd` | Runs a shell command, or a list joined with `&&` |
| `copy` | `copy` | Copies a file, or a directory's contents, into the image |
| `set_envs`, `set_workdir`, `set_user` | `setEnvs`, `setWorkdir`, `setUser` | Apply to the steps after them |
| `set_start_cmd(start, ready)` | `setStartCmd(start, ready)` | Runs a program in each session and waits until `ready` exits 0 |

`copy` reads from the working directory, or from the directory given to
`Template(...)`, up to 100 MB. Inside a copied directory it leaves out `.git`,
`node_modules`, `.venv`, `__pycache__`, `.env` files and links. A
directory with nothing left to copy is an error.

An environment value is literal, except that a variable can extend itself:
`set_envs({"PATH": "/opt/bin:$PATH"})`. If the base image has its own non-root
user, name it with `set_user`; otherwise the steps after `apt_install`, and the
session, run as root.

The base image needs `/bin/sh`. The names follow E2B's `Template`, so code
written for it moves with the import; `to_dockerfile()` shows what is built.

## Names and limits

An image is stored as a template named `img-` plus a hash of the Dockerfile,
the copied files and the start command. The same content always finds the same
template, from either language. A base tag that moved, such as `python:3.13-slim`,
does not rebuild it; delete the template to build again.

Images count toward your plan's templates (Hobby 3, Pro 20, Scale 100), and each
change to the content makes a new one. At the limit, `Sandbox.create` first
removes images whose build failed. It never removes one that works: delete
old ones with `gregale sandbox template delete <name>` or `Template.delete(name)`.
Use `Template.build(image, "my-image")` to publish under your own name, then
start sessions with `Sandbox.create("my-image")`. Add a tag, as in
`"my-image:v2"`, to
[keep a build or go back to it](sandbox-migration.md#name-and-roll-back-template-builds).

## Related

- [Add system packages to a function](functions-image-in-code.md)
- [Build a template from a Dockerfile](sandbox-migration.md#build-a-template)
