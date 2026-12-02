import json
import logging
import uuid
import pika

from src.config.settings import settings
from src.models.messages import validate_media_task
from src.services.media_provider import build_provider
from src.services.file_service import upload_generated_file
from src.messaging.publisher import publish_result

log = logging.getLogger(__name__)

def build_result(task: dict, stored_file: dict) -> dict:
    return {
        "messageId": str(uuid.uuid4()),
        "messageType": "MEDIA_GENERATION_RESULT",
        "schemaVersion": task["schemaVersion"],
        "jobId": task["jobId"],
        "taskId": task["taskId"],
        "campaignId": task["campaignId"],
        "companyId": task["companyId"],
        "attempt": task["attempt"],
        "correlationId": task["correlationId"],
        "status": "SUCCEEDED",
        # Confirm this output reference field with Campaign Manager.
        "outputRef": stored_file["fileId"],
        "contentType": stored_file["contentType"],
        "sizeBytes": stored_file["sizeBytes"],
        "error": None,
    }

def process_task(channel, method, properties, body, provider) -> None:
    try:
        task = json.loads(body.decode("utf-8"))
        if not isinstance(task, dict):
            raise ValueError("Task body must be a JSON object.")
        validate_media_task(task)

        content, content_type, extension = provider.generate(task)
        if content_type not in {"image/png", "image/jpeg", "image/webp", "video/mp4"}:
            raise ValueError(f"Unsupported generated media content type: {content_type}")

        stored = upload_generated_file(
            content=content,
            content_type=content_type,
            extension=extension,
            task_id=task["taskId"],
            run=task["run"],
        )
        result = build_result(task, stored)

        # Publisher confirms are enabled on this channel before consuming.
        publish_result(channel, result)
        channel.basic_ack(delivery_tag=method.delivery_tag)
        log.info("Task %s completed; stored file %s", task["taskId"], stored["fileId"])
    except Exception:
        log.exception("Media task failed; message will be requeued")
        # This is a safe development fallback, not the final retry policy.
        # Configure broker DLX/retry queues and permanent-vs-transient classification
        # with Alfredo before production to avoid an endless requeue loop.
        channel.basic_nack(delivery_tag=method.delivery_tag, requeue=True)

def run_consumer() -> None:
    params = pika.URLParameters(settings.rabbitmq_url)
    connection = pika.BlockingConnection(params)
    channel = connection.channel()
    channel.confirm_delivery()

    # Queue/exchange declaration and binding are owned by the broker deployment.
    # Do not silently declare an exchange here: permissions/topology belong to Alfredo.
    channel.basic_qos(prefetch_count=1)
    provider = build_provider(settings.media_provider)

    def callback(ch, method, properties, body):
        process_task(ch, method, properties, body, provider)

    channel.basic_consume(queue=settings.media_queue, on_message_callback=callback, auto_ack=False)
    log.info("Consuming queue %s; publishing to exchange %s / routing key %s",
             settings.media_queue, settings.results_exchange, settings.results_routing_key)
    try:
        channel.start_consuming()
    finally:
        if connection.is_open:
            connection.close()
