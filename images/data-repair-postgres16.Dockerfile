# Platform-owned shared base for one-shot, networkless repair rehearsal.
# Publish immutable ext4 artifacts and configure their byte digests explicitly.
FROM postgres:16@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84
COPY images/rootfs-skel/ /
RUN mkdir -p /etc/faas /repair && \
    printf '%s\n' 'postgres:x:999:999:PostgreSQL:/var/lib/postgresql:/bin/sh' >> /etc/passwd && \
    printf '%s\n' 'postgres:x:999:' >> /etc/group && \
    printf '%s\n' '{"kind":"data_repair","version":1}' > /etc/faas/data-repair.json && \
    rm -f /etc/faas/execution.json /etc/faas/app-task.json /etc/faas/job.json /etc/faas/build.json /etc/shadow
# Gregale's rootfs publisher installs the current static guest-init as /init.
# Neither the image entrypoint nor any application process is executed.
