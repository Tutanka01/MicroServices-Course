"""Initial v1 guidelines, loaded the first time the service starts."""

import json
from datetime import datetime, timezone

from app.db import connect

# Example starting rules for each channel (values to be confirmed with the team).
# rules: free text for the LLM. formatSpecifications: limits the generation-worker checks.
# The platform administrator will publish better versions later (v2, v3...).
INITIAL_GUIDELINES = {
    "LINKEDIN": {
        "rules": [
            "Use a professional tone.",
            "Open with a strong first line.",
            "Use emojis sparingly.",
            "End with a call to action.",
        ],
        "formatSpecifications": {
            "POST": {"maxChars": 3000, "maxHashtags": 3},
            "ARTICLE": {"minWords": 600, "maxWords": 2000},
        },
    },
    "INSTAGRAM": {
        "rules": [
            "Use a friendly, visual tone.",
            "Put the key message in the first line.",
            "End with a call to action.",
        ],
        "formatSpecifications": {
            "CAPTION": {"maxChars": 2200},
            "HASHTAGS": {"minHashtags": 3, "maxHashtags": 5},
        },
    },
    "TIKTOK": {
        "rules": [
            "Use a casual tone.",
            "Hook the viewer in the first 3 seconds.",
            "Keep sentences short and easy to say out loud.",
        ],
        "formatSpecifications": {
            "VIDEO_SCRIPT": {"maxWords": 450},
            "CAPTION": {"maxChars": 2200, "maxHashtags": 5},
        },
    },
    "WEB": {
        "rules": [
            "Use an informative tone.",
            "Use headings to organise the article.",
            "Include the main keyword in the first paragraph.",
        ],
        "formatSpecifications": {
            "BLOG_ARTICLE": {"minWords": 600, "maxWords": 1500},
            "META_DESCRIPTION": {"maxChars": 160},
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