FROM mirror.gcr.io/library/node:22-alpine@sha256:6a0bf90f61533d4e81c50cde9fef48e29ee57f96ad8c8fe55b1d2dbeb234cb5f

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
    apk add --no-cache bash flock postgresql18 postgresql18-client valkey valkey-cli && \
    sed -i -e 's/^node:/app:/' -e '/^app:/s#/home/node:#/home/app:#' /etc/passwd && \
    sed -i 's/^node:/app:/' /etc/group && \
    mv /home/node /home/app && \
    mkdir -p /workspace /etc/faas && chown 1000:1000 /workspace && \
    printf '%s\n' '.sandbox-services' > /etc/faas/workspace-archive-exclude

COPY --chmod=0755 sandbox-services.sh /usr/local/bin/sandbox-services

ENV HOME=/home/app
WORKDIR /workspace
USER 1000:1000
CMD ["/bin/sh"]
