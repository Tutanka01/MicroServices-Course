
from src.services.media_provider import SimulatedMediaProvider

provider = SimulatedMediaProvider()

image_path = provider.generate_image(
    "Generate a promotional image for an industrial technology company"
)

print("Image generated successfully!")
print("Saved at:", image_path)
