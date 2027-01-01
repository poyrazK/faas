# The code interpreter's sandbox image (ADR-20261027090013 step 14).
#
# Sessions created with preset code-interpreter boot this image as an image
# session (apid FAAS_SANDBOX_CODE_INTERPRETER_IMAGE names its published
# digest). guest-init stays PID 1 and starts the driver below on the first
# code call, as the session's user; each code context is its own Jupyter
# kernel. Python (ipykernel) and Bash (bash_kernel) are reached over IPC
# sockets in /run/gregale-code. JavaScript and TypeScript run in Deno's
# kernel, which takes TCP alone: loopback ports, and only messages signed with
# the key in its private connection file (ADR-20270101094500).
#
# The Python packages are pinned with hashes in requirements.txt, compiled
# from requirements.in with pip-compile --generate-hashes.
FROM cgr.dev/chainguard/wolfi-base:latest@sha256:1b4dfd90f611a62cff61d230aa6d9ced17626bae9f3364ea9eacd68768cd5ec6
# Deno comes from its own release: Wolfi's package (2.8.2) has a kernel that
# never sends a run's value.
ARG DENO_VERSION=2.9.10
ARG DENO_SHA256=8ce63c0f2940d01c56d01c24669876398f2308ace98791f0648e882e09cb2b63
RUN apk add --no-cache curl && \
    curl -fsSL --retry 3 -o /tmp/deno.zip \
      "https://github.com/denoland/deno/releases/download/v${DENO_VERSION}/deno-x86_64-unknown-linux-gnu.zip" && \
    echo "${DENO_SHA256}  /tmp/deno.zip" | sha256sum -c - && \
    unzip -q /tmp/deno.zip -d /usr/bin && chmod 0755 /usr/bin/deno && \
    rm -f /tmp/deno.zip && apk del curl && \
    deno --version
COPY --chmod=0644 images/sandbox-code-interpreter/requirements.txt /tmp/requirements.txt
RUN apk add --no-cache bash ca-certificates git python-3.13 py3.13-pip libstdc++ && \
    mkdir -p /usr/local/bin && \
    ln -sf /usr/bin/python3.13 /usr/local/bin/python3 && \
    python3.13 -m pip install --no-cache-dir --require-hashes --only-binary=:all: --break-system-packages -r /tmp/requirements.txt && \
    python3.13 -m ipykernel install --name python3 --prefix /usr/local && \
    python3.13 -m bash_kernel.install --prefix /usr/local && \
    python3.13 -m pip uninstall -y --break-system-packages pip && \
    rm -f /tmp/requirements.txt /etc/shadow && \
    mkdir -p /opt/gregale/code-interpreter /usr/local/share/jupyter/kernels/deno /workspace && \
    (id app >/dev/null 2>&1 || adduser -D -u 1000 app) && \
    chown 1000:1000 /workspace
COPY --chmod=0644 images/sandbox-code-interpreter/deno-kernel.json /usr/local/share/jupyter/kernels/deno/kernel.json
COPY --chmod=0644 images/sandbox-code-interpreter/charts.py /opt/gregale/code-interpreter/charts.py
COPY --chmod=0755 images/sandbox-code-interpreter/driver.py /opt/gregale/code-interpreter/driver.py
ENV MPLBACKEND=module://matplotlib_inline.backend_inline \
    MPLCONFIGDIR=/tmp/matplotlib
WORKDIR /workspace
