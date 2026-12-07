# API gateway image: the official Traefik image with our configuration baked in.
# v3.6: older releases (v3.1 included) cannot talk to Docker Engine 29 and find no container.
# Nothing secret inside: the TLS certificate is mounted read-only on /certs at run time.
FROM traefik:v3.6

COPY traefik/traefik.yml /etc/traefik/traefik.yml
COPY traefik/dynamic/ /etc/traefik/dynamic/
# Local plugins are read from ./plugins-local/src/<moduleName>, relative to the working dir.
WORKDIR /
COPY plugins/correlationid/ /plugins-local/src/brightfield/correlationid/

# 80 redirects to 443; 8082 (ping, metrics) is for the backend network only, never published.
EXPOSE 80 443 8082

# Ready when the ping answers on the internal entrypoint (traefik.yml).
HEALTHCHECK --interval=10s --timeout=3s --start-period=10s --retries=3 \
    CMD ["traefik", "healthcheck", "--ping"]
