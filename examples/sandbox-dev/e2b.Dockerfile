# Linux/amd64 Node 22 Alpine base used by the shared agent image.
FROM mirror.gcr.io/library/node:22-alpine@sha256:12f54cafa58d0e96554ae05871e29663ff7241836377dc9a7916449b8adb062c

ARG PNPM_VERSION=11.29.0
ARG GH_VERSION=2.106.1
ARG GH_SHA256=1bbab1a7006c882dcfb729ea48dd592958b0a681b38da26692018f941955266d

# Match the patched npm and Git LFS bundled in agent-base.
ARG NPM_VERSION=11.21.2
ARG NPM_SHA256=8ad8563b81e71b90ef405b140bccf3ba9b5e7884ab210bd49ee4e2f4bc6f61f5
ARG GIT_LFS_VERSION=3.8.1
ARG GIT_LFS_SHA256=1939307bef808580f7c8954ede7072889d7e76721f5d6fdc4ab110bf907330ab
ARG GIT_LFS_REVISION=a662a6db
ARG GIT_LFS_GO_VERSION=go1.26.11
ARG GIT_LFS_X_NET_VERSION=v0.62.0

RUN cd /tmp && \
    npm pack "npm@${NPM_VERSION}" --silent && \
    echo "${NPM_SHA256}  /tmp/npm-${NPM_VERSION}.tgz" | sha256sum -c - && \
    npm install -g --offline --no-audit --no-fund "/tmp/npm-${NPM_VERSION}.tgz" && \
    test "$(npm --version)" = "${NPM_VERSION}" && \
    rm -rf /root/.npm "/tmp/npm-${NPM_VERSION}.tgz"

RUN apk upgrade --no-cache && \
    apk add --no-cache \
      bash bind-tools build-base ca-certificates curl file git \
      iproute2-ss jq nano openssh-client openssl patch postgresql18-client procps-ng py3-pip python3 \
      python3-dev ripgrep sqlite unzip uv valkey-cli xz zip zstd && \
    apk add --no-cache --virtual .git-lfs-build go && \
    curl -fsSL --retry 3 -o /tmp/git-lfs.tar.gz \
      "https://github.com/git-lfs/git-lfs/releases/download/v${GIT_LFS_VERSION}/git-lfs-v${GIT_LFS_VERSION}.tar.gz" && \
    echo "${GIT_LFS_SHA256}  /tmp/git-lfs.tar.gz" | sha256sum -c - && \
    tar -xzf /tmp/git-lfs.tar.gz -C /tmp && \
    (cd "/tmp/git-lfs-${GIT_LFS_VERSION}" && \
      export GOTOOLCHAIN="${GIT_LFS_GO_VERSION}" GOMODCACHE=/tmp/git-lfs-mod GOCACHE=/tmp/git-lfs-build && \
      go get "golang.org/x/net@${GIT_LFS_X_NET_VERSION}" && \
      CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/git-lfs/git-lfs/v3/config.GitCommit=${GIT_LFS_REVISION}" \
        -o /usr/local/bin/git-lfs ./git-lfs.go) && \
    rm -rf "/tmp/git-lfs-${GIT_LFS_VERSION}" /tmp/git-lfs-mod /tmp/git-lfs-build /tmp/git-lfs.tar.gz && \
    apk del .git-lfs-build && \
    git lfs install --system --skip-repo && \
    curl -fsSL --retry 3 -o /tmp/gh.tar.gz \
      "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_amd64.tar.gz" && \
    echo "${GH_SHA256}  /tmp/gh.tar.gz" | sha256sum -c - && \
    tar -xOzf /tmp/gh.tar.gz "gh_${GH_VERSION}_linux_amd64/bin/gh" > /usr/local/bin/gh && \
    chmod 0755 /usr/local/bin/gh && rm /tmp/gh.tar.gz && \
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
    test "$(git lfs version | cut -d ' ' -f 1)" = "git-lfs/${GIT_LFS_VERSION}" && \
    gh --version && \
    uv --version && \
    psql --version && \
    valkey-cli --version && \
    nano --version && \
    ps --version && \
    free --version && \
    ss --version

CMD ["/bin/sh"]
