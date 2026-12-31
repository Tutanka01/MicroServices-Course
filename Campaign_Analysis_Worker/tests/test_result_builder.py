from src.result_builder import MAX_LIST_ITEMS, MAX_STRING_LENGTH, build_structured_summary


def test_long_values_are_truncated():
    summary = build_structured_summary(
        {"summary": "a" * 600, "keyMessages": ["b" * 300] * 20, "tone": "  "}
    )

    assert len(summary["summary"]) == MAX_STRING_LENGTH
    assert summary["summary"].endswith("...")
    assert len(summary["keyMessages"]) == MAX_LIST_ITEMS
    assert all(len(item) == 240 for item in summary["keyMessages"])
    assert "tone" not in summary
