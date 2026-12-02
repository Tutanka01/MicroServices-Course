"""Initial v1 guidelines, loaded the first time the service starts."""

import json
from datetime import datetime, timezone

from app.db import connect

# Example starting rules for each channel (to be confirmed with the team).
# The platform administrator will publish better versions later (v2, v3...).
INITIAL_GUIDELINES = {
    "LINKEDIN": {
        "rules": {"tone": "professional", "maxHashtags": 3, "emojis": "minimal", "callToAction": True},
        "formatSpecifications": {
            "post": {"maxChars": 3000},
            "image": {"aspectRatio": "1.91:1", "minWidthPx": 1200},
        },
    },
    "INSTAGRAM": {
        "rules": {"tone": "friendly", "maxHashtags": 5, "emojis": "allowed", "callToAction": True},
        "formatSpecifications": {
            "caption": {"maxChars": 2200},
            "image": {"aspectRatio": "4:5"},
            "reel": {"aspectRatio": "9:16", "maxSeconds": 180},
        },
    },
    "TIKTOK": {
        "rules": {"tone": "casual", "hookWithinSeconds": 3, "maxHashtags": 5},
        "formatSpecifications": {
            "video": {"aspectRatio": "9:16", "maxSeconds": 600},
            "caption": {"maxChars": 4000},
        },
    },
    "WEB": {
        "rules": {"tone": "informative", "seo": {"titleMaxChars": 60, "metaDescriptionMaxChars": 160}},
        "formatSpecifications": {
            "blogArticle": {"minWords": 600, "maxWords": 1500, "useHeadings": True},
        },
    },
}

INSERT_V1 = (
    "INSERT INTO guideline_versions (channel, version, version_number, rules, "
    "format_specifications, change_note, published_by, published_at, is_active) "
    "VALUES (?, 'v1', 1, ?, ?, 'Initial guidelines', 'system', ?, 1)"
)


def seed_initial_guidelines(database_path: str) -> None:
    """Insert an active v1 for every channel that has no versions yet."""
    published_at = datetime.now(timezone.utc).isoformat(timespec="seconds")
    connection = connect(database_path)
    try:
        with connection:
            for channel, guideline in INITIAL_GUIDELINES.items():
                has_versions = connection.execute(
                    "SELECT 1 FROM guideline_versions WHERE channel = ? LIMIT 1", (channel,)
                ).fetchone()
                if has_versions:
                    continue
                connection.execute(
                    INSERT_V1,
                    (
                        channel,
                        json.dumps(guideline["rules"]),
                        json.dumps(guideline["formatSpecifications"]),
                        published_at,
                    ),
                )
    finally:
        connection.close()