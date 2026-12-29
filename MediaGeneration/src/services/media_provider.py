
import textwrap
import time
import unicodedata
from dataclasses import dataclass
from io import BytesIO

from PIL import Image, ImageDraw, ImageFont

from src.config import settings


# One per channel, all dark enough for white text.
BACKGROUNDS = {
    "LINKEDIN": (10, 74, 122),
    "INSTAGRAM": (138, 28, 92),
    "TIKTOK": (28, 28, 32),
    "WEB": (20, 89, 74),
}
WHITE = (255, 255, 255)
# Pillow's built-in font has no accented letters and lacks these symbols: they would print as boxes.
# shortcut: other scripts still print as boxes, ship a font file if briefs ever need them.
FALLBACKS = str.maketrans({
    "\u2013": "-", "\u2014": "-", "\u2022": "-", "\u20ac": "EUR", "\u00a3": "GBP",
    "\u0153": "oe", "\u0152": "OE", "\u00e6": "ae", "\u00c6": "AE", "\u00df": "ss",
})


def _drawable(text):
    """Spell text with characters the font has: "\u00e9t\u00e9" becomes "ete"."""
    decomposed = unicodedata.normalize("NFKD", text)
    return "".join(c for c in decomposed if not unicodedata.combining(c)).translate(FALLBACKS)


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
        channel = str(task["channel"]).upper()
        prompt = _drawable(str(task["input"]["prompt"]))

        background = BACKGROUNDS.get(channel, BACKGROUNDS["WEB"])
        image = Image.new("RGB", (width, height), background)
        draw = ImageDraw.Draw(image)

        unit = min(width, height)
        margin = unit // 16

        def font(divisor):
            return ImageFont.load_default(size=max(10, unit // divisor))

        draw.text((margin, margin), "Brightfield", font=font(11), fill=WHITE)
        draw.text((margin, margin + unit // 8), channel, font=font(24), fill=WHITE)
        rule_y = margin + unit // 8 + unit // 16
        draw.line((margin, rule_y, width - margin, rule_y), fill=WHITE, width=max(1, unit // 256))

        label, label_font = "Simulated image", font(32)
        pad = unit // 64
        left, top, right, bottom = draw.textbbox((0, 0), label, font=label_font)
        box_top = height - margin - (bottom - top) - 2 * pad
        draw.rounded_rectangle(
            (margin, box_top, margin + right - left + 2 * pad, height - margin), radius=pad, fill=WHITE
        )
        draw.text((margin + pad - left, box_top + pad - top), label, font=label_font, fill=background)

        body = font(26)
        line_height = max(1, int(body.size * 1.4))
        text_top = rule_y + unit // 24
        # Characters per line from the width of an "n", wider than the average: lines stay inside.
        columns = max(1, int((width - 2 * margin) // body.getlength("n")))
        max_lines = max(1, (box_top - unit // 24 - text_top) // line_height)
        for i, line in enumerate(textwrap.wrap(prompt, columns, max_lines=max_lines, placeholder="\u2026")):
            draw.text((margin, text_top + i * line_height), line, font=body, fill=WHITE)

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
