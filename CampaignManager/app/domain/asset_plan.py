"""Assets produced for each channel (SAD Table 5: about 8 text and 4 media assets).

Text kinds match the catalogue of the generation worker
(campaign-generation-worker/contracts/campaign.generation.requested.schema.json).
Media is one IMAGE per channel: the media worker does not support VIDEO yet.
"""

from dataclasses import dataclass

from app.domain.enums import Channel, TaskType

TEXT_ASSETS: dict[Channel, tuple[str, ...]] = {
    Channel.LINKEDIN: ("POST", "ARTICLE"),
    Channel.INSTAGRAM: ("CAPTION", "HASHTAGS"),
    Channel.TIKTOK: ("VIDEO_SCRIPT", "CAPTION"),
    Channel.WEB: ("BLOG_ARTICLE", "META_DESCRIPTION"),
}

MEDIA_ASSETS: dict[Channel, tuple[str, ...]] = {channel: ("IMAGE",) for channel in Channel}


@dataclass(frozen=True)
class PlannedTask:
    task_type: TaskType
    channel: Channel
    asset_kind: str


def build_plan(channels: list[Channel], include_media: bool) -> list[PlannedTask]:
    """Return the generation tasks of a job, channel by channel, text before media.

    The packaging task is not part of the plan: it is created when every asset is final.
    """
    plan: list[PlannedTask] = []
    for channel in dict.fromkeys(Channel(c) for c in channels):  # dedupe, keep order
        plan += [
            PlannedTask(TaskType.TEXT_GENERATION, channel, kind) for kind in TEXT_ASSETS[channel]
        ]
        if include_media:
            plan += [
                PlannedTask(TaskType.MEDIA_GENERATION, channel, kind)
                for kind in MEDIA_ASSETS[channel]
            ]
    return plan
