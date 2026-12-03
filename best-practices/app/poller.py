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
from collections.abc import Callable
from dataclasses import dataclass
from html.parser import HTMLParser
from urllib.parse import urlparse

from app.db import save_source_check
from app.models import Channel

logger = logging.getLogger("best-practices.poller")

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
        logger.error("Cannot read sources file %s: %s", sources_path, type(error).__name__)
        return []
    if not isinstance(data, dict):
        logger.error("Sources file %s must be a JSON object", sources_path)
        return []
    sources = []
    for channel_name, urls in data.items():
        if channel_name not in Channel.__members__ or not isinstance(urls, list):
            logger.warning("Skipping unknown channel in sources file: %s", channel_name)
            continue
        for url in urls:
            if is_web_url(url):
                sources.append(Source(Channel(channel_name), url))
            else:
                logger.warning("Skipping source that is not an http(s) URL for %s", channel_name)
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
    checked = changed = errors = 0
    for source in load_sources(sources_path):
        checked += 1
        try:
            new_hash = content_hash(fetch(source.url))
        except Exception as error:  # timeout, HTTP 404/500, DNS, bad page...
            logger.warning("Source %s could not be read: %s", source.url, type(error).__name__)
            new_hash = None
            errors += 1
        try:
            if save_source_check(database_path, source.channel.value, source.url, new_hash):
                changed += 1
                logger.info("Change detected for %s at %s", source.channel.value, source.url)
        except Exception as error:  # for example the database is busy: try again next round
            logger.error("Could not save the check of %s: %s", source.url, type(error).__name__)
            errors += 1
    return PollResult(checked, changed, errors)


async def poll_forever(database_path: str, sources_path: str, interval_seconds: int) -> None:
    """Run the poller now and then every interval, until the service stops."""
    while True:
        try:
            # In a separate thread: downloading pages must not block the API requests
            result = await asyncio.to_thread(run_once, database_path, sources_path)
            logger.info("Poll finished: %s checked, %s changed, %s errors", result.checked, result.changed, result.errors)
        except Exception as error:  # never let the poller stop the service
            logger.error("Poll round failed: %s", type(error).__name__)
        await asyncio.sleep(interval_seconds)
