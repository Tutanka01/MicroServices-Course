"""Errors shared by the Campaign Analysis Worker modules."""

from __future__ import annotations


class NonRetryableTaskError(Exception):
    """Domain or validation error that should fail immediately without retrying."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message
