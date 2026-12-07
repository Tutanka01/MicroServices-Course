# Dynamic configuration

Traefik watches this folder (`/etc/traefik/dynamic` in the image) and reloads any change without a restart.
It holds what Docker labels cannot express: `tls.yml` (TLS 1.2+, the certificate on `/certs`) and `middlewares.yml` (security headers and a per-IP rate limit on every route; a per-user rate limit and a body limit that a service adds to its router).
The routes of the services come from their own Docker labels.
