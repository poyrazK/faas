# Developer sandbox

This template includes Node 22, Python, a native build toolchain, Git LFS,
archive tools, `gh`, `uv`, `pnpm`, `psql`, `valkey-cli`, and `nano`.
Use `ps`, `free`, and `ss -lntp` to inspect processes, memory, and listening ports.

Publishing requires a Pro or Scale account. The native toolchain puts this
template above the 256 MiB full-image limit on Free and Hobby.

From the repository root, publish the template and start a session.

```sh
gregale sandbox template publish ./examples/sandbox-dev --name sandbox-dev
gregale sandbox session create --template sandbox-dev
```

The default pnpm version is available offline. Corepack also honors a
project's `packageManager` pin and can fetch it with registry access.

## Install Python dependencies

Alpine manages the system Python. Create a virtual environment for your project.

```sh
python3 -m venv .venv
.venv/bin/python -m pip install -r requirements.txt
```

## Reuse dependency downloads

Run the command that matches your project to keep downloads in `/workspace`.
The cache can then travel with a persisted workspace or a persistent session.

```sh
npm ci --cache /workspace/.cache/npm
pnpm install --frozen-lockfile --store-dir /workspace/.cache/pnpm
uv sync --locked --cache-dir /workspace/.cache/uv
```

For projects that need local database servers, use the
[Postgres and Valkey template](../sandbox-services/README.md).
