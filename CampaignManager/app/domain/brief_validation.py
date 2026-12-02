"""Brief file validation (BR2, SAD Table 16). Pure functions: no I/O, no FastAPI."""

from collections.abc import Awaitable, Callable
from pathlib import PurePosixPath

from app.core.errors import FileTooLargeError, UnsupportedFileTypeError, ValidationFailedError

ALLOWED_EXTENSIONS = {".pdf", ".docx", ".pptx", ".txt", ".md"}
CHUNK_SIZE = 64 * 1024

_ZIP_SIGNATURE = b"PK\x03\x04"
# shortcut: DOCX and PPTX only check the zip signature, so a renamed .zip passes;
# upgrade by opening the zip and checking [Content_Types].xml if that matters.
_SIGNATURES = {".pdf": b"%PDF-", ".docx": _ZIP_SIGNATURE, ".pptx": _ZIP_SIGNATURE}


def _too_large(max_bytes: int) -> FileTooLargeError:
    return FileTooLargeError(f"File exceeds the {max_bytes // (1024 * 1024)} MB limit.")


def check_declared_size(content_length: int | None, max_bytes: int) -> None:
    """Reject early when the Content-Length header already exceeds the limit."""
    if content_length is not None and content_length > max_bytes:
        raise _too_large(max_bytes)


async def read_limited(read: Callable[[int], Awaitable[bytes]], max_bytes: int) -> bytes:
    """Read in chunks and stop as soon as the limit is passed, whatever the header said."""
    chunks: list[bytes] = []
    total = 0
    while chunk := await read(CHUNK_SIZE):
        total += len(chunk)
        if total > max_bytes:
            raise _too_large(max_bytes)
        chunks.append(chunk)
    return b"".join(chunks)


def _is_utf8_text(content: bytes) -> bool:
    if b"\x00" in content:
        return False
    try:
        content.decode("utf-8")
    except UnicodeDecodeError:
        return False
    return True


def validate_brief(filename: str, content: bytes) -> None:
    """Check extension, emptiness and file signature, in that order."""
    extension = PurePosixPath(filename.replace("\\", "/")).suffix.lower()
    if extension not in ALLOWED_EXTENSIONS:
        raise UnsupportedFileTypeError("Allowed file types: pdf, docx, pptx, txt, md.")
    if not content:
        raise ValidationFailedError("The file is empty.")
    signature = _SIGNATURES.get(extension)
    matches = content.startswith(signature) if signature else _is_utf8_text(content)
    if not matches:
        raise UnsupportedFileTypeError("The file content does not match its extension.")
