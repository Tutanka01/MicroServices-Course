import dataclasses
import unittest
from io import BytesIO
from unittest.mock import patch

from PIL import Image

from src.config import settings
from src.services.media_provider import SimulatedMediaProvider, _drawable


def generate(channel="WEB", prompt="test"):
    task = {"channel": channel, "input": {"prompt": prompt}}
    return SimulatedMediaProvider().generate(task, timeout_seconds=5)


class ProviderTests(unittest.TestCase):

    def test_generates_png(self):
        asset = generate()
        self.assertEqual(asset.content_type, "image/png")
        self.assertTrue(asset.content.startswith(b"\x89PNG\r\n\x1a\n"))

    def test_same_input_gives_same_bytes(self):
        self.assertEqual(generate(prompt="same").content, generate(prompt="same").content)

    def test_one_background_per_channel(self):
        colours = {
            Image.open(BytesIO(generate(channel).content)).getpixel((0, 0))
            for channel in ("LINKEDIN", "INSTAGRAM", "TIKTOK", "WEB")
        }
        self.assertEqual(len(colours), 4)

    def test_long_text_stays_inside_the_margins(self):
        image = Image.open(BytesIO(generate(prompt="word " * 100 + "x" * 500).content))
        background = image.getpixel((0, 0))
        right = image.crop((image.width - 60, 0, image.width, image.height))
        self.assertEqual(right.getcolors(), [(60 * image.height, background)])

    def test_accents_are_spelled_without_missing_glyphs(self):
        self.assertEqual(_drawable("\u00c9t\u00e9 \u2014 c\u0153ur, 30 \u20ac"), "Ete - coeur, 30 EUR")

    def test_unusual_characters_and_tiny_images_do_not_crash(self):
        generate(prompt="\u6f22\u5b57 \U0001f600 \x00 \ud800 " + "y" * 1000)
        tiny = dataclasses.replace(settings, image_width=32, image_height=32)
        with patch("src.services.media_provider.settings", tiny):
            generate(prompt="too small to hold any text")


if __name__ == "__main__":
    unittest.main()
