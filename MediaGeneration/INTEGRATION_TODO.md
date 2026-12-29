# Still open

1. **Real image provider:** only the simulator exists (`PROVIDER_MODE=simulated`). An adapter must enforce its own deadline (`IMAGE_PROVIDER_TIMEOUT_S`), the healthcheck limit in the `Dockerfile` must be raised to match, and a call longer than the RabbitMQ heartbeat must not block the connection.
2. **Video:** not produced. The worker rejects non-IMAGE tasks and no duration limit is defined.
