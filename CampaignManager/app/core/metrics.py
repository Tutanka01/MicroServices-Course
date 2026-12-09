"""Prometheus metrics (SAD Table 14 and section 6.2).

Each replica exposes its own /metrics; Prometheus scrapes every replica separately.
Routes are labelled with their template (/campaigns/{campaign_id}), never the raw path,
so ids never become label values.
"""

import time

from prometheus_client import Counter, Gauge, Histogram

HTTP_REQUESTS = Counter(
    "http_requests_total", "HTTP requests handled.", ["method", "route", "status"]
)
HTTP_DURATION = Histogram(
    "http_request_duration_seconds",
    "HTTP request duration, for p50/p95 latency (P1).",
    ["method", "route"],
    buckets=(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30),
)
BRIEFS_UPLOADED = Counter("briefs_uploaded_total", "Briefs accepted and stored.")
JOBS_CREATED = Counter("jobs_created_total", "Generation jobs created.")
IDEMPOTENT_REPLAYS = Counter(
    "idempotent_replays_total", "POST /generate answered from a stored Idempotency-Key."
)
TASKS_DISPATCHED = Counter(
    "tasks_dispatched_total", "Asset tasks published to the workers.", ["task_type"]
)
RESULTS_CONSUMED = Counter(
    "results_consumed_total",
    "Events read from campaign.results, by outcome "
    "(applied, duplicate, invalid, unhandled, requeued).",
    ["outcome"],
)
TASKS_TIMED_OUT = Counter(
    "tasks_timed_out_total", "Tasks and brief analyses failed by the watchdog.", ["task_type"]
)
ASSETS_RETRIED = Counter("assets_retried_total", "Failed assets sent again by a user retry.")
FILES_COMPENSATED = Counter(
    "files_compensated_total",
    "Deletes of unused task files in the File Service, by outcome (done, failed).",
    ["outcome"],
)
JOBS_FINISHED = Counter("jobs_finished_total", "Jobs that reached a final status.", ["status"])
JOB_DURATION = Histogram(
    "job_duration_seconds",
    "From job creation to its final status.",
    ["status"],
    buckets=(10, 30, 60, 120, 300, 600, 900, 1200, 1800, 3600),
)
JOBS_BY_STATUS = Gauge("jobs", "Jobs per status, all companies, read at scrape time.", ["status"])

UNMATCHED_ROUTE = "unmatched"


def route_template(scope) -> str:
    """/api/v1/campaigns/cmp_1 -> /api/v1/campaigns/{campaign_id}.

    Built from the path and its matched parameters, because nested routers only keep the
    path relative to their own prefix.
    """
    if scope.get("route") is None:
        return UNMATCHED_ROUTE
    names = {str(value): name for name, value in scope.get("path_params", {}).items()}
    return "/".join(
        f"{{{names[part]}}}" if part in names else part for part in scope["path"].split("/")
    )


class MetricsMiddleware:
    """Count every HTTP request and measure its duration, labelled by route template."""

    def __init__(self, app):
        self.app = app

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http":
            await self.app(scope, receive, send)
            return

        status = {"code": 500}  # stays 500 if the app raises before answering

        async def send_with_status(message):
            if message["type"] == "http.response.start":
                status["code"] = message["status"]
            await send(message)

        start = time.perf_counter()
        try:
            await self.app(scope, receive, send_with_status)
        finally:
            template = route_template(scope)
            HTTP_DURATION.labels(scope["method"], template).observe(time.perf_counter() - start)
            HTTP_REQUESTS.labels(scope["method"], template, str(status["code"])).inc()
