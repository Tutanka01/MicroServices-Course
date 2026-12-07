"""Poller of the Public Channel Sources (the public docs of each social network).

Every POLL_INTERVAL_SECONDS it reads each source, keeps only the visible text and compares its
SHA-256 with the last visit. A different hash is saved as a PENDING change for the admin.
The poller never publishes a guideline by itself, and an error here must never stop the service.
"""

import asyncio
import hashlib
import json
import logging
import urllib.request
import uuid
from collections.abc import Callable
from dataclasses import dataclass
from html.parser import HTMLParser
from urllib.parse import urlparse

from app.db import save_source_check
from app.models import Channel
from app.observability import SOURCE_CHANGES, SOURCE_CHECKS, correlation_id_var, log_event

FETCH_TIMEOUT_SECONDS = 10
# A documentation page is far smaller: anything bigger is refused (protects memory)
MAX_PAGE_BYTES = 2 * 1024 * 1024


@dataclass(frozen=True)
class Source:
    channel: Channel
    url: str


@dataclass(frozen=True)
class PollResult:
    checked: int
    changed: int
    errors: int


class VisibleTextParser(HTMLParser):
    """Collect the text a person would see: no tags, no scripts, no styles."""

    HIDDEN_TAGS = {"script", "style", "noscript", "template"}

    def __init__(self) -> None:
        super().__init__()
        self.parts: list[str] = []
        self.hidden_depth = 0

    def handle_starttag(self, tag, attrs):
        if tag in self.HIDDEN_TAGS:
            self.hidden_depth += 1

    def handle_endtag(self, tag):
        if tag in self.HIDDEN_TAGS and self.hidden_depth > 0:
            self.hidden_depth -= 1

    def handle_data(self, data):
        if self.hidden_depth == 0:
            self.parts.append(data)


def visible_text(html: str) -> str:
    """The visible text of a page, with all extra spaces and line breaks removed."""
    parser = VisibleTextParser()
    parser.feed(html)
    parser.close()
    return " ".join(" ".join(parser.parts).split())


def content_hash(html: str) -> str:
    """SHA-256 of the visible text: changing only spaces or a script does not count as a change."""
    return hashlib.sha256(visible_text(html).encode("utf-8")).hexdigest()


def is_web_url(url: object) -> bool:
    """Only http:// and https:// addresses (never file:// or others)."""
    if not isinstance(url, str):
        return False
    parsed = urlparse(url)
    return parsed.scheme in ("http", "https") and bool(parsed.netloc)


def load_sources(sources_path: str) -> list[Source]:
    """Read the list of sources, for example {"LINKEDIN": ["http://..."]}.

    A wrong entry is skipped with a warning; a missing or broken file gives an empty list.
    """
    try:
        with open(sources_path, encoding="utf-8") as file:
            data = json.load(file)
    except (OSError, ValueError) as error:
        log_event("sources_file_unreadable", logging.ERROR, path=sources_path, errorType=type(error).__name__)
        return []
    if not isinstance(data, dict):
        log_event("sources_file_invalid", logging.ERROR, path=sources_path)
        return []
    sources = []
    for channel_name, urls in data.items():
        if channel_name not in Channel.__members__ or not isinstance(urls, list):
            log_event("source_skipped", logging.WARNING, reason="unknown channel or not a list")
            continue
        for url in urls:
            if is_web_url(url):
                sources.append(Source(Channel(channel_name), url))
            else:
                log_event("source_skipped", logging.WARNING, channel=channel_name, reason="not an http(s) URL")
    return sources


def fetch_page(url: str) -> str:
    """Download a page as text. Raises an error on timeout, HTTP error or a too big page."""
    request = urllib.request.Request(url, headers={"User-Agent": "brightfield-best-practices-poller"})
    with urllib.request.urlopen(request, timeout=FETCH_TIMEOUT_SECONDS) as response:
        body = response.read(MAX_PAGE_BYTES + 1)
        if len(body) > MAX_PAGE_BYTES:
            raise ValueError("page too big")
        charset = response.headers.get_content_charset() or "utf-8"
        return body.decode(charset, errors="replace")


def run_once(database_path: str, sources_path: str, fetch: Callable[[str], str] = fetch_page) -> PollResult:
    """Check every source once. One broken source never stops the others."""
    # One id per round, so all the log lines of this round can be found together
    context_token = correlation_id_var.set(f"poll-{uuid.uuid4()}")
    try:
        result = check_all_sources(database_path, sources_path, fetch)
        log_event("poll_finished", checked=result.checked, changed=result.changed, errors=result.errors)
        return result
    finally:
        correlation_id_var.reset(context_token)


def check_all_sources(database_path: str, sources_path: str, fetch: Callable[[str], str]) -> PollResult:
    """The work of one poller round (see run_once)."""
    checked = changed = errors = 0
    for source in load_sources(sources_path):
        checked += 1
        try:
            new_hash = content_hash(fetch(source.url))
        except Exception as error:  # timeout, HTTP 404/500, DNS, bad page...
            log_event("source_check_failed", logging.WARNING, channel=source.channel.value, url=source.url,
                      errorType=type(error).__name__)
            new_hash = None
            errors += 1
            SOURCE_CHECKS.labels("error").inc()
        else:
            SOURCE_CHECKS.labels("ok").inc()
        try:
            if save_source_check(database_path, source.channel.value, source.url, new_hash):
                changed += 1
                SOURCE_CHANGES.labels(source.channel.value).inc()
                log_event("source_change_detected", channel=source.channel.value, url=source.url)
        except Exception as error:  # for example the database is busy: try again next round
            log_event("source_check_not_saved", logging.ERROR, url=source.url, errorType=type(error).__name__)
            errors += 1
    return PollResult(checked, changed, errors)


async def poll_forever(database_path: str, sources_path: str, interval_seconds: int) -> None:
    """Run the poller now and then every interval, until the service stops."""
    while True:
        try:
            # In a separate thread: downloading pages must not block the API requests
            await asyncio.to_thread(run_once, database_path, sources_path)
        except Exception as error:  # never let the poller stop the service
            log_event("poll_failed", logging.ERROR, errorType=type(error).__name__)
        await asyncio.sleep(interval_seconds)
