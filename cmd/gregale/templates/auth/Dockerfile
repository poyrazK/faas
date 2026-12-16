# GoTrue (supabase/auth) v2.197.0, linux/amd64 manifest of the index
# sha256:1736a63078f5922b198c4cbe50f80ab9a2d3b54fe8b7b6cfb2e9dc5dbbc12c6b.
# Gregale builders are x86_64; the index's arm64 variant ships an unusable
# binary, so the platform manifest is pinned directly (ADR-1190).
#
# The image builds on the Gregale node24 runner base (ADR-20261206194000):
# Gregale's builder sets GREGALE_RUNNER_NODE24 to the base the node boots, so
# the app layer holds only GoTrue, this code and its dependencies, and fits
# the Free plan's app layer limit. The default, node:24-trixie-slim (the image
# runner-node24 is built from), keeps a build without that argument working:
# a local docker build, or a builder from before it.
ARG GREGALE_RUNNER_NODE24=node@sha256:60587baa7c895cf438d44f691e4ac8248b36c13b26be77332f874bebb3a64201
FROM supabase/gotrue@sha256:839f529492d116b4e8b7777c953a27c381d34c15a744b1bcefde5eefaa1f9f9f AS gotrue
# The runner base ships no npm, so dependencies install and migrations verify
# in node:24-trixie-slim (the same Node major), pinned like GoTrue so a
# rebuild never picks up a different image.
FROM node@sha256:60587baa7c895cf438d44f691e4ac8248b36c13b26be77332f874bebb3a64201 AS deps
WORKDIR /app
COPY --from=gotrue /usr/local/etc/auth/migrations /app/gotrue-migrations
COPY migrations.sha256 /app/migrations.sha256
# Every upstream migration must match the pinned release byte for byte,
# including the one file the release runner overlays, before it can run.
RUN cd /app/gotrue-migrations \
 && sha256sum --check --strict --quiet /app/migrations.sha256 \
 && test "$(ls | wc -l)" -eq "$(wc -l < /app/migrations.sha256)"
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --ignore-scripts

FROM ${GREGALE_RUNNER_NODE24}
WORKDIR /app
COPY --from=gotrue /usr/local/bin/auth /usr/local/bin/gotrue-auth
COPY --from=gotrue /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=deps /app/gotrue-migrations /app/gotrue-migrations
COPY --from=deps /app/migrations.sha256 /app/migrations.sha256
COPY --from=deps /app/node_modules /app/node_modules
COPY overlay/ /app/overlay/
COPY package.json ./
COPY config.mjs server.mjs authz.mjs admin.mjs email.mjs emails.mjs events.mjs impersonation.mjs logs.mjs oauth.mjs orgsso.mjs realtime.mjs retention.mjs scim.mjs signups.mjs sms.mjs sso.mjs storage.mjs workflows.mjs migrate.mjs product-email.mjs team.mjs upstream-migrate.mjs serviceaccounts.mjs attempts.mjs security.mjs sends.mjs securitylog.mjs testusers.mjs legacy.mjs orgimport.mjs forwarded.mjs disposable-domains.txt ./
COPY sql/ ./sql/
COPY ui/ ./ui/
EXPOSE 8080
CMD ["node", "server.mjs"]
