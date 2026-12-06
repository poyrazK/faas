FROM mirror.gcr.io/library/node:22-alpine@sha256:12f54cafa58d0e96554ae05871e29663ff7241836377dc9a7916449b8adb062c

RUN apk upgrade --no-cache && \
    apk add --no-cache bash postgresql18 postgresql18-client valkey valkey-cli && \
    sed -i -e 's/^node:/app:/' -e '/^app:/s#/home/node:#/home/app:#' /etc/passwd && \
    sed -i 's/^node:/app:/' /etc/group && \
    mv /home/node /home/app && \
    mkdir -p /workspace && chown 1000:1000 /workspace

COPY --chmod=0755 sandbox-services.sh /usr/local/bin/sandbox-services

ENV HOME=/home/app
WORKDIR /workspace
USER 1000:1000
CMD ["/bin/sh"]
