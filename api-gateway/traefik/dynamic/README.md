# Dynamic configuration

Traefik watches this folder (`/etc/traefik/dynamic` in the image) and reloads any change without a restart.
It holds what Docker labels cannot express: `tls.yml` (TLS 1.2+, the certificate on `/certs`) and `middlewares.yml` (security headers on every HTTPS answer).
The routes of the services come from their own Docker labels.
