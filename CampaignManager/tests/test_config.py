import pytest
from pydantic import ValidationError

from app.config import Settings


def test_log_level_is_normalised_to_upper_case() -> None:
    assert Settings(log_level="info").log_level == "INFO"


def test_unknown_log_level_is_rejected_with_a_clear_error() -> None:
    with pytest.raises(ValidationError, match="log_level"):
        Settings(log_level="verbose")
