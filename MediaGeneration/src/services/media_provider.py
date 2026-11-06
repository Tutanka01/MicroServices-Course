
from pathlib import Path
from uuid import uuid4
from textwrap import wrap

from PIL import Image, ImageDraw, ImageFont


class SimulatedMediaProvider:
    """Simulates image generation locally for development and testing."""

    def __init__(self, output_dir: str = "media/generated"):
        self.output_dir = Path(output_dir)
        self.output_dir.mkdir(parents=True, exist_ok=True)

    def generate_image(self, prompt: str) -> str:
        """
        Creates a simple PNG image containing the supplied prompt.

        Returns the path to the generated image.
        """

        if not prompt.strip():
            raise ValueError("The image prompt cannot be empty.")

        # Create an image
        image = Image.new("RGB", (1024, 1024), color="#EAF2F8")
        draw = ImageDraw.Draw(image)

        # Load a font
        font = ImageFont.load_default()

        # Add a title
        draw.text(
            (50, 50),
            "SIMULATED MEDIA GENERATION",
            fill="#1F4E79",
            font=font
        )

        # Add the prompt, split into lines
        lines = wrap(prompt, width=45)

        y_position = 150

        for line in lines:
            draw.text(
                (50, y_position),
                line,
                fill="#222222",
                font=font
            )
            y_position += 35

        # Save the generated image
        filename = f"{uuid4().hex}.png"
        output_path = self.output_dir / filename

        image.save(output_path)

        return str(output_path)
