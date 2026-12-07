# The code interpreter's sandbox image (ADR-20261027090013 step 14).
#
# Sessions created with preset code-interpreter boot this image as an image
# session (apid FAAS_SANDBOX_CODE_INTERPRETER_IMAGE names its published
# digest). guest-init stays PID 1 and starts the driver below on the first
# code call, as the session's user; each code context is its own ipykernel,
# reached over IPC sockets in /run/gregale-code, never a TCP port.
#
# The Python packages are pinned with hashes in requirements.txt, compiled
# from requirements.in with pip-compile --generate-hashes.
FROM cgr.dev/chainguard/wolfi-base:latest@sha256:6a3573125ca3bb0e712dd36ec766f6e18a4d30b2f9ebea4cce0a6aef835bbcbd
COPY --chmod=0644 images/sandbox-code-interpreter/requirements.txt /tmp/requirements.txt
RUN apk add --no-cache bash ca-certificates git python-3.13 py3.13-pip libstdc++ && \
    mkdir -p /usr/local/bin && \
    ln -sf /usr/bin/python3.13 /usr/local/bin/python3 && \
    python3.13 -m pip install --no-cache-dir --require-hashes --only-binary=:all: --break-system-packages -r /tmp/requirements.txt && \
    python3.13 -m ipykernel install --name python3 --prefix /usr/local && \
    python3.13 -m pip uninstall -y --break-system-packages pip && \
    rm -f /tmp/requirements.txt /etc/shadow && \
    mkdir -p /opt/gregale/code-interpreter /workspace && \
    (id app >/dev/null 2>&1 || adduser -D -u 1000 app) && \
    chown 1000:1000 /workspace
COPY --chmod=0755 images/sandbox-code-interpreter/driver.py /opt/gregale/code-interpreter/driver.py
ENV MPLBACKEND=module://matplotlib_inline.backend_inline \
    MPLCONFIGDIR=/tmp/matplotlib
WORKDIR /workspace
