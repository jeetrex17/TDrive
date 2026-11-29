FROM ubuntu:22.04

# The hosted runner's network path does not reliably allow HTTP package
# downloads on port 80. Use HTTPS and retry transient mirror failures rather
# than failing the Linux build before the AppImage itself is exercised.
RUN sed -i \
       -e 's|http://archive.ubuntu.com/ubuntu|https://archive.ubuntu.com/ubuntu|g' \
       -e 's|http://security.ubuntu.com/ubuntu|https://security.ubuntu.com/ubuntu|g' \
       /etc/apt/sources.list \
    && printf 'Acquire::Retries "5";\\nAcquire::http::Timeout "30";\\nAcquire::https::Timeout "30";\\n' \
       > /etc/apt/apt.conf.d/80-tdrive-network-retries \
    && apt-get update \
    && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
       ca-certificates dbus-x11 fonts-dejavu-core imagemagick libegl1 libgl1 \
       libgl1-mesa-dri procps x11-apps x11-utils xdotool xvfb \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --create-home --uid 1000 smoke

COPY smoke-appimage.sh /usr/local/bin/smoke-appimage
RUN chmod 755 /usr/local/bin/smoke-appimage
USER smoke
WORKDIR /home/smoke
ENTRYPOINT ["/usr/local/bin/smoke-appimage"]
