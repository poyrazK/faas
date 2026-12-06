# Linux/amd64 Node 22 Alpine base used by the shared agent image.
FROM mirror.gcr.io/library/node:22-alpine@sha256:12f54cafa58d0e96554ae05871e29663ff7241836377dc9a7916449b8adb062c

ARG PNPM_VERSION=10.34.9

# Match the patched npm bundled in agent-base.
ARG NPM_VERSION=11.21.2
ARG NPM_SHA256=8ad8563b81e71b90ef405b140bccf3ba9b5e7884ab210bd49ee4e2f4bc6f61f5

RUN cd /tmp && \
    npm pack "npm@${NPM_VERSION}" --silent && \
    echo "${NPM_SHA256}  /tmp/npm-${NPM_VERSION}.tgz" | sha256sum -c - && \
    npm install -g --offline --no-audit --no-fund "/tmp/npm-${NPM_VERSION}.tgz" && \
    test "$(npm --version)" = "${NPM_VERSION}" && \
    rm -rf /root/.npm "/tmp/npm-${NPM_VERSION}.tgz"

RUN apk upgrade --no-cache && \
    apk add --no-cache \
      bash bind-tools build-base ca-certificates curl file git git-lfs github-cli \
      iproute2-ss jq nano openssh-client openssl patch postgresql18-client procps-ng py3-pip python3 \
      python3-dev ripgrep sqlite unzip uv valkey-cli xz zip zstd && \
    corepack enable pnpm && \
    sed -i -e 's/^node:/app:/' -e '/^app:/s#/home/node:#/home/app:#' /etc/passwd && \
    sed -i 's/^node:/app:/' /etc/group && \
    mv /home/node /home/app && \
    mkdir -p /workspace && chown 1000:1000 /workspace

ENV HOME=/home/app
WORKDIR /workspace
USER 1000:1000

# Cache the default in the sandbox user's home. Projects can pin their own
# compatible pnpm version in package.json.
RUN corepack install --global "pnpm@${PNPM_VERSION}"
RUN --network=none \
    test "$(pnpm --version)" = "${PNPM_VERSION}" && \
    gh --version && \
    uv --version && \
    psql --version && \
    valkey-cli --version && \
    nano --version && \
    ps --version && \
    free --version && \
    ss --version

CMD ["/bin/sh"]
