# The sandbox desktop image (ADR-20261124075005).
#
# An agent-pool imaged stages this image as the shared desktop base (drive0,
# FAAS_SANDBOX_DESKTOP_BASE_REF names its published digest), and sessions
# created with preset desktop boot it under the platform sandbox layer
# (ADR-20261124075005 amendment 2). guest-init
# stays PID 1; agentd's start command, gregale-desktop start, runs as the
# session's user (uid 1000) and brings up Xvfb on :0, Xfce, two x11vnc
# servers on loopback (one view only) and noVNC on 6080 and 6081. Agents
# act on the screen with gregale-desktop (xdotool, the X protocol, ImageMagick,
# wmctrl) and read it as an accessibility tree (AT-SPI, amendment 9) and as
# text (Tesseract with its English data, amendment 25).
# Nothing is setuid; the microVM is the sandbox. There is no
# xfce4-session, systemd user session or x11-xserver-utils (and so no cpp):
# gregale-desktop starts Xfce's parts itself under dbus-run-session.
FROM mirror.gcr.io/library/debian:13-slim@sha256:110eb7328fd5fe79e6ffe98b9049db1d444f645f6978f5b3575aefdf998d4dea
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && \
    apt-get install -y --no-install-recommends \
      ca-certificates bash procps python3 dbus dbus-x11 tzdata \
      xvfb x11-utils xauth xdg-utils \
      xfwm4 xfce4-panel xfdesktop4 xfce4-settings xfconf thunar xfce4-terminal mousepad \
      adwaita-icon-theme-legacy hicolor-icon-theme \
      x11vnc novnc python3-websockify \
      xdotool wmctrl xclip imagemagick tesseract-ocr \
      at-spi2-core gir1.2-atspi-2.0 python3-gi \
      chromium \
      libreoffice-calc libreoffice-writer libreoffice-impress libreoffice-gtk3 \
      fonts-dejavu-core fonts-liberation fonts-noto-core fonts-noto-color-emoji \
      fonts-noto-cjk fonts-crosextra-carlito fonts-crosextra-caladea && \
    apt-get clean && rm -rf /var/lib/apt/lists/* /usr/share/doc/* /usr/share/man/* && \
    find / -xdev -perm /6000 -type f -exec chmod a-s {} + && \
    (id app >/dev/null 2>&1 || useradd -m -u 1000 -s /bin/bash app) && \
    mkdir -p /workspace && chown 1000:1000 /workspace
# gregale-desktop runs from a module compiled here, behind a launcher, so an
# action does not compile the 90 KB script first (amendment 16: 17 ms each).
COPY --chmod=0644 images/sandbox-desktop/gregale-desktop /usr/local/lib/gregale-desktop/gregale_desktop.py
COPY --chmod=0755 images/sandbox-desktop/gregale-desktop-launcher /usr/local/bin/gregale-desktop
# COPY --chmod gives the directory it creates the file's mode too.
RUN chmod 0755 /usr/local/lib/gregale-desktop && \
    python3 -m compileall -q --invalidation-mode unchecked-hash /usr/local/lib/gregale-desktop
COPY --chmod=0644 images/sandbox-desktop/index.html /usr/share/novnc/index.html
COPY --chmod=0644 images/sandbox-desktop/chromium-flags /etc/chromium.d/gregale
COPY --chmod=0644 images/sandbox-desktop/display.sh /etc/profile.d/gregale-display.sh
COPY --chmod=0644 images/sandbox-desktop/xfwm4.xml /etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfwm4.xml
COPY --chmod=0644 images/sandbox-desktop/xfce4-desktop.xml /etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-desktop.xml
COPY --chmod=0644 images/sandbox-desktop/xfce4-panel.xml /etc/xdg/xfce4/xfconf/xfce-perchannel-xml/xfce4-panel.xml
# Xfce's preferred web browser: Debian's default, sensible-browser, made
# `open` of a URL ask which program to use instead of opening Chromium.
COPY --chmod=0644 images/sandbox-desktop/helpers.rc /etc/xdg/xfce4/helpers.rc
# LibreOffice (amendment 28): settings for an agent, start options, and what
# opens PDFs and plain text.
COPY --chmod=0644 images/sandbox-desktop/libreoffice.xcd /usr/lib/libreoffice/share/registry/gregale.xcd
COPY --chmod=0644 images/sandbox-desktop/mimeapps.list /etc/xdg/mimeapps.list
COPY --chmod=0755 images/sandbox-desktop/office-launcher /usr/local/bin/libreoffice
RUN for name in soffice localc lowriter loimpress; do \
      test -x "/usr/bin/${name}" && ln -s libreoffice "/usr/local/bin/${name}" || exit 1; \
    done
ENV DISPLAY=:0
WORKDIR /workspace
