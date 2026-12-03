import pytest

from app.domain.asset_plan import MEDIA_ASSETS, TEXT_ASSETS, PlannedTask, build_plan
from app.domain.enums import Channel, TaskType

ALL_CHANNELS = list(Channel)


def test_four_channels_with_media_give_8_text_and_4_images() -> None:
    plan = build_plan(ALL_CHANNELS, include_media=True)

    text = [t for t in plan if t.task_type == TaskType.TEXT_GENERATION]
    media = [t for t in plan if t.task_type == TaskType.MEDIA_GENERATION]
    assert len(plan) == 12
    assert len(text) == 8
    assert [t.asset_kind for t in media] == ["IMAGE"] * 4


def test_without_media_only_text_tasks() -> None:
    plan = build_plan(ALL_CHANNELS, include_media=False)

    assert len(plan) == 8
    assert {t.task_type for t in plan} == {TaskType.TEXT_GENERATION}


def test_one_channel_keeps_its_own_catalogue_in_order() -> None:
    plan = build_plan([Channel.LINKEDIN], include_media=True)

    assert plan == [
        PlannedTask(TaskType.TEXT_GENERATION, Channel.LINKEDIN, "POST"),
        PlannedTask(TaskType.TEXT_GENERATION, Channel.LINKEDIN, "ARTICLE"),
        PlannedTask(TaskType.MEDIA_GENERATION, Channel.LINKEDIN, "IMAGE"),
    ]


def test_channels_given_as_strings_and_duplicated_are_planned_once() -> None:
    plan = build_plan(["WEB", "WEB"], include_media=False)

    assert [t.asset_kind for t in plan] == ["BLOG_ARTICLE", "META_DESCRIPTION"]


def test_unknown_channel_is_rejected() -> None:
    with pytest.raises(ValueError):
        build_plan(["FAX"], include_media=False)


def test_every_channel_has_a_catalogue() -> None:
    assert set(TEXT_ASSETS) == set(Channel)
    assert set(MEDIA_ASSETS) == set(Channel)


def test_text_kinds_match_the_generation_worker_catalogue() -> None:
    # Copied from campaign.generation.requested.schema.json (allOf per channel).
    worker_catalogue = {
        Channel.LINKEDIN: {"POST", "ARTICLE"},
        Channel.INSTAGRAM: {"CAPTION", "HASHTAGS"},
        Channel.TIKTOK: {"VIDEO_SCRIPT", "CAPTION"},
        Channel.WEB: {"BLOG_ARTICLE", "META_DESCRIPTION"},
    }
    assert {channel: set(kinds) for channel, kinds in TEXT_ASSETS.items()} == worker_catalogue
