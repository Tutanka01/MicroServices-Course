"""Tests for the format specifications model."""

import pytest
from pydantic import ValidationError

from app.models import FormatSpec


def test_missing_limits_mean_no_limit():
    assert FormatSpec(maxChars=160).model_dump(exclude_none=True) == {"maxChars": 160}


@pytest.mark.parametrize("spec", [{"maxLength": 100}, {"maxChars": 0}, {"maxWords": -5}, {"maxChars": "many"}])
def test_unknown_or_wrong_limits_are_refused(spec):
    with pytest.raises(ValidationError):
        FormatSpec(**spec)