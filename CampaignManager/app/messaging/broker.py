"""RabbitMQ connection (ADR-04, agreement CM-D1).

The broker owns the topology: message-broker/definitions.json declares every exchange and
queue, and the campaign-manager user has configure permission ^$. This service never creates
anything; it only checks with passive declarations that the queues it uses exist.

Messages are published through the default exchange (routing key = queue name) on a channel
with publisher confirms. Results arrive on the campaign.results queue.
"""

import asyncio

import aio_pika
import structlog
from aio_pika.abc import AbstractRobustChannel, AbstractRobustConnection
from yarl import URL

ANALYSIS_QUEUE = "campaign.analysis"
GENERATION_QUEUE = "campaign.generation"
MEDIA_QUEUE = "campaign.media"
PACKAGE_QUEUE = "campaign.package"
RESULTS_QUEUE = "campaign.results"
QUEUES = (ANALYSIS_QUEUE, GENERATION_QUEUE, MEDIA_QUEUE, PACKAGE_QUEUE, RESULTS_QUEUE)

MAX_RETRY_DELAY_S = 30.0

log = structlog.get_logger()


class Broker:
    """One robust connection and one confirmed channel, shared by the whole process.

    After the first successful connect, aio-pika reconnects and reopens the channel by itself.
    """

    def __init__(self, url: str, connect_timeout_s: float, reconnect_interval_s: float) -> None:
        self._url = url
        self._connect_timeout_s = connect_timeout_s
        self._reconnect_interval_s = reconnect_interval_s
        self._connection: AbstractRobustConnection | None = None
        self.channel: AbstractRobustChannel | None = None

    @property
    def host(self) -> str:
        """Host and port only, so the password never reaches the logs."""
        url = URL(self._url)
        return f"{url.host}:{url.port}"

    async def connect(self) -> None:
        """Connect, open the confirmed channel and check every queue. Raises on failure."""
        connection = await aio_pika.connect_robust(
            self._url,
            timeout=self._connect_timeout_s,
            reconnect_interval=self._reconnect_interval_s,
            client_properties={"connection_name": "campaign-manager"},
        )
        try:
            # on_return_raises: a mandatory message that no queue takes raises instead of
            # resolving like a confirmed one.
            channel = await connection.channel(publisher_confirms=True, on_return_raises=True)
            for name in QUEUES:
                await channel.declare_queue(name, passive=True)
        except BaseException:
            await connection.close()
            raise
        self._connection, self.channel = connection, channel

    async def connect_until_ready(self, stop: asyncio.Event) -> None:
        """Retry connect() with backoff until it succeeds or `stop` is set.

        The API keeps answering while the broker is down; /health/ready reports it.
        """
        delay = self._reconnect_interval_s
        while not stop.is_set():
            try:
                await self.connect()
                log.info("rabbitmq_connected", host=self.host)
                return
            except Exception as error:
                log.warning(
                    "rabbitmq_connect_failed", host=self.host, error=type(error).__name__,
                    retry_in_s=delay,
                )  # fmt: skip
            try:
                await asyncio.wait_for(stop.wait(), timeout=delay)
            except TimeoutError:
                delay = min(delay * 2, MAX_RETRY_DELAY_S)

    def is_ready(self) -> bool:
        """True while the connection is up and the channel open (false during a reconnect)."""
        return (
            self._connection is not None
            and self._connection.connected.is_set()
            and self.channel is not None
            and not self.channel.is_closed
        )

    async def ready_check(self) -> bool:
        return self.is_ready()

    async def close(self) -> None:
        if self._connection is not None:
            await self._connection.close()
        self._connection, self.channel = None, None
