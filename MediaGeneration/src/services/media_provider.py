from io import BytesIO
from PIL import Image, ImageDraw

class MediaProviderError(RuntimeError):
    pass

class SimulatedMediaProvider:
    """Local image-only provider used to test the worker pipeline."""
    def generate(self, task: dict) -> tuple[bytes, str, str]:
        media_type = str(task.get("mediaType", "IMAGE")).upper()
        if media_type != "IMAGE":
            raise MediaProviderError(
                "The simulated provider only generates PNG images. Configure a real video provider for VIDEO tasks."
            )
        prompt = task.get("prompt", "Brightfield generated image")
        image = Image.new("RGB", (1024, 1024), "#eef0f7")
        draw = ImageDraw.Draw(image)
        draw.rounded_rectangle((70, 70, 954, 954), radius=42, fill="#ffffff", outline="#d9dced", width=4)
        draw.text((120, 150), "BRIGHTFIELD · SIMULATED OUTPUT", fill="#6d63ad")
        draw.text((120, 250), str(prompt)[:100], fill="#26324a")
        channel = task.get("channel")
        if channel:
            draw.text((120, 330), f"Channel: {channel}", fill="#68738a")
        buffer = BytesIO()
        image.save(buffer, format="PNG")
        return buffer.getvalue(), "image/png", "png"

def build_provider(name: str):
    if name == "simulated":
        return SimulatedMediaProvider()
    raise MediaProviderError(
        f"Unsupported MEDIA_PROVIDER={name!r}. Implement and register the selected provider adapter."
    )
