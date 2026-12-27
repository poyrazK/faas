# The tools a hosted agent run has, on Debian: Harbor installs its agents here.
FROM node:22-bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates curl git procps python3 python3-jsonschema ripgrep \
 && rm -rf /var/lib/apt/lists/*
COPY input/ /input/
