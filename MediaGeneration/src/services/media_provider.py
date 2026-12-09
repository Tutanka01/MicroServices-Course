
import time
from dataclasses import dataclass
from io import BytesIO

from PIL import Image, ImageDraw

from src.config import settings


@dataclass
class GeneratedAsset:
    content: bytes
    content_type: str
    filename: str


class SimulatedMediaProvider:
    """Local deterministic PNG generator for demo; not an AI provider."""

    def generate(self, task: dict, timeout_seconds: float) -> GeneratedAsset:
        if timeout_seconds <= 0:
            raise ValueError("timeout_seconds must be positive")

        started = time.monotonic()

        width, height = settings.image_width, settings.image_height
        image = Image.new("RGB", (width, height), (245, 247, 250))
        draw = ImageDraw.Draw(image)

        channel = str(task["channel"]).upper()
        prompt = str(task["input"]["prompt"])

        draw.rectangle(
            (30, 30, width - 30, height - 30),
            outline=(40, 70, 110),
            width=5,
        )
        draw.text((60, 70), f"BRIGHTFUL | {channel}", fill=(25, 45, 75))
        draw.text((60, 120), prompt[:120], fill=(35, 35, 35))

        out = BytesIO()
        image.save(out, format="PNG", optimize=True)

        elapsed = time.monotonic() - started
        if elapsed > timeout_seconds:
            raise TimeoutError(
                f"Image generation exceeded its {timeout_seconds}s budget "
                f"(elapsed: {elapsed:.2f}s)"
            )

        return GeneratedAsset(
            out.getvalue(),
            "image/png",
            f"{channel.lower()}-image.png",
        )


def get_provider():
    if settings.provider_mode == "simulated":
        return SimulatedMediaProvider()

    raise RuntimeError(
        f"PROVIDER_MODE={settings.provider_mode!r} has no adapter. "
        "Configure a real provider adapter before production use."
    )
