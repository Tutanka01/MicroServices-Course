import asyncio

import pytest

from app.core.errors import FileTooLargeError, UnsupportedFileTypeError, ValidationFailedError
from app.domain.brief_validation import (
    CHUNK_SIZE,
    check_declared_size,
    display_name,
    read_limited,
    validate_brief,
)

MB = 1024 * 1024
LIMIT = 20 * MB

VALID = [
    ("brief.pdf", b"%PDF-1.7 content"),
    ("brief.docx", b"PK\x03\x04 content"),
    ("brief.pptx", b"PK\x03\x04 content"),
    ("brief.txt", "texto con acentos: café".encode()),
    ("brief.md", b"# Title\n\nBody"),
    ("BRIEF.PDF", b"%PDF-1.7 content"),
]


@pytest.mark.parametrize(("filename", "content"), VALID)
def test_valid_briefs_pass(filename: str, content: bytes) -> None:
    validate_brief(filename, content)


@pytest.mark.parametrize(
    ("filename", "content"),
    [
        ("malware.exe", b"MZ\x90\x00"),
        ("image.png", b"\x89PNG\r\n\x1a\n"),
        ("no_extension", b"%PDF-1.7"),
        ("double.pdf.exe", b"%PDF-1.7"),
        ("fake.pdf", b"this is plain text, not a pdf"),
        ("fake.docx", b"%PDF-1.7"),
        ("binary.txt", b"hello\x00world"),
        ("broken.md", b"\xff\xfe\xfa not utf-8"),
    ],
)
def test_unsupported_or_mismatched_files_are_415(filename: str, content: bytes) -> None:
    with pytest.raises(UnsupportedFileTypeError):
        validate_brief(filename, content)


def test_empty_file_is_400() -> None:
    with pytest.raises(ValidationFailedError):
        validate_brief("brief.pdf", b"")


def test_declared_size_over_the_limit_is_413() -> None:
    with pytest.raises(FileTooLargeError):
        check_declared_size(25 * MB, LIMIT)


def test_declared_size_missing_or_within_the_limit_passes() -> None:
    check_declared_size(None, LIMIT)
    check_declared_size(LIMIT, LIMIT)


def test_read_limited_stops_early_when_the_stream_is_too_big() -> None:
    reads = 0

    async def read(size: int) -> bytes:
        nonlocal reads
        reads += 1
        return b"x" * size if reads * size <= 25 * MB else b""

    with pytest.raises(FileTooLargeError):
        asyncio.run(read_limited(read, LIMIT))

    assert reads * CHUNK_SIZE <= LIMIT + CHUNK_SIZE  # did not consume the whole 25 MB


def test_read_limited_returns_the_content_within_the_limit() -> None:
    data = b"a" * (CHUNK_SIZE * 2 + 10)
    position = 0

    async def read(size: int) -> bytes:
        nonlocal position
        chunk = data[position : position + size]
        position += size
        return chunk

    assert asyncio.run(read_limited(read, LIMIT)) == data


@pytest.mark.parametrize(
    ("filename", "content", "content_type"),
    [
        ("brief.PDF", b"%PDF-1.7", "application/pdf"),
        (
            "brief.docx",
            b"PK",
            "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
        ),
        (
            "brief.pptx",
            b"PK",
            "application/vnd.openxmlformats-officedocument.presentationml.presentation",
        ),
        ("notes.txt", b"hello", "text/plain"),
        ("notes.md", b"# hello", "text/markdown"),
    ],
)
def test_validate_brief_returns_the_canonical_type(
    filename: str, content: bytes, content_type: str
) -> None:
    assert validate_brief(filename, content) == content_type


@pytest.mark.parametrize(
    ("filename", "expected"),
    [("brief.pdf", "brief.pdf"), ("C:\\docs\\brief.pdf", "brief.pdf"), ("../../etc/x.md", "x.md")],
)
def test_display_name_keeps_only_the_last_path_element(filename: str, expected: str) -> None:
    assert display_name(filename) == expected
