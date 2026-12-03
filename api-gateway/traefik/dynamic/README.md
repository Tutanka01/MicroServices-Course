# Dynamic configuration

Traefik watches this folder (`/etc/traefik/dynamic` in the image) and reloads any change without a restart.
It holds what Docker labels cannot express: TLS options and shared middlewares.
The routes of the services come from their own Docker labels.
