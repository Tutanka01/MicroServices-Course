"""
Turn an uploaded brief (PDF, DOCX, PPTX, TXT or Markdown) into clean text.

The files are untrusted uploads: every failure becomes a `NonRetryableTaskError` with code
`INPUT_UNREADABLE` and a message that the web app shows to the user as is.
"""

from __future__ import annotations

import codecs
import io
import re
import zipfile
from typing import Final
from xml.etree import ElementTree

from pypdf import PdfReader

from src.errors import NonRetryableTaskError

MAX_TEXT_CHARS: Final[int] = 200_000
# Total uncompressed XML read from one DOCX/PPTX (zip bomb protection).
MAX_XML_BYTES: Final[int] = 20 * 1024 * 1024
# shortcut: pages are capped but not CPU time; extract in a subprocess with a timeout if
# hostile PDFs become a problem.
MAX_PDF_PAGES: Final[int] = 500

NO_TEXT_MESSAGE: Final[str] = (
    "No readable text in this file. A scanned or image-only document cannot be analysed."
)
DAMAGED_MESSAGE: Final[str] = "This file is damaged or password-protected and cannot be read."
TOO_LARGE_MESSAGE: Final[str] = "This document is too large to analyse."
UNSUPPORTED_MESSAGE: Final[str] = (
    "This file type cannot be analysed. Use PDF, DOCX, PPTX, TXT or Markdown."
)

_OOXML = "application/vnd.openxmlformats-officedocument."
_WORD_NS = "{http://schemas.openxmlformats.org/wordprocessingml/2006/main}"
_DRAWING_NS = "{http://schemas.openxmlformats.org/drawingml/2006/main}"
_FALLBACK_TAG = "{http://schemas.openxmlformats.org/markup-compatibility/2006}Fallback"


def _unreadable(message: str) -> NonRetryableTaskError:
    return NonRetryableTaskError(code="INPUT_UNREADABLE", message=message)


def extract_text(data: bytes, content_type: str) -> str:
    """Return the text of a brief. CPU-bound: call it with `asyncio.to_thread` from async code."""
    media_type = content_type.split(";")[0].strip().lower()
    extractor = _EXTRACTORS.get(media_type)
    if extractor is None:
        raise _unreadable(UNSUPPORTED_MESSAGE)

    try:
        text = extractor(data)
    except NonRetryableTaskError:
        raise
    except Exception as exc:  # parsers raise many types; none of their texts reaches the user
        raise _unreadable(DAMAGED_MESSAGE) from exc

    # Lone surrogates (broken PDF fonts) would make the JSON request to the LLM fail.
    text = text.replace("\x00", "").encode("utf-8", "replace").decode("utf-8")
    text = text.strip()[:MAX_TEXT_CHARS]
    if not text:
        raise _unreadable(NO_TEXT_MESSAGE)
    return text


def _plain_text(data: bytes) -> str:
    if data.startswith((codecs.BOM_UTF16_LE, codecs.BOM_UTF16_BE)):
        return data.decode("utf-16")
    try:
        return data.decode("utf-8-sig")
    except UnicodeDecodeError:  # accented text saved by Windows editors
        return data.decode("cp1252", errors="replace")


def _pdf_text(data: bytes) -> str:
    pages: list[str] = []
    length = 0
    for page in PdfReader(io.BytesIO(data)).pages[:MAX_PDF_PAGES]:
        pages.append(page.extract_text())
        length += len(pages[-1])
        if length >= MAX_TEXT_CHARS:
            break
    return "\n".join(pages)


def _docx_text(data: bytes) -> str:
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        return _ooxml_text(archive, ["word/document.xml"], _WORD_NS)


def _pptx_text(data: bytes) -> str:
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        slides = {
            int(match.group(1)): name
            for name in archive.namelist()
            if (match := re.fullmatch(r"ppt/slides/slide(\d+)\.xml", name))
        }
        return _ooxml_text(archive, [slides[number] for number in sorted(slides)], _DRAWING_NS)


def _ooxml_text(archive: zipfile.ZipFile, names: list[str], namespace: str) -> str:
    """Join the paragraphs of the XML parts, one line each, in document order."""
    chunks: list[str] = []
    budget = MAX_XML_BYTES
    for name in names:
        # Office only writes these two; bzip2/LZMA cannot be decompressed with a memory bound.
        if archive.getinfo(name).compress_type not in (zipfile.ZIP_STORED, zipfile.ZIP_DEFLATED):
            raise _unreadable(DAMAGED_MESSAGE)
        with archive.open(name) as member:
            xml = member.read(budget + 1)  # bounded read: the declared size may lie
        if len(xml) > budget:
            raise _unreadable(TOO_LARGE_MESSAGE)
        budget -= len(xml)

        root = ElementTree.fromstring(xml, parser=ElementTree.XMLParser(target=_NoDtdBuilder()))
        # Word stores a text box twice (Choice and Fallback): keep one copy.
        for parent in list(root.iter()):
            for fallback in parent.findall(_FALLBACK_TAG):
                parent.remove(fallback)

        for element in root.iter():
            if element.tag == f"{namespace}p":
                chunks.append("\n")
            elif element.tag == f"{namespace}t":
                chunks.append(element.text or "")
            elif element.tag == f"{namespace}tab" and not element.attrib:  # not a tab stop
                chunks.append("\t")
            elif element.tag in (f"{namespace}br", f"{namespace}cr"):
                chunks.append("\n")
        chunks.append("\n")
    return "\n".join(line for line in "".join(chunks).split("\n") if line.strip())


class _NoDtdBuilder(ElementTree.TreeBuilder):
    """Refuse any DTD (entity expansion), whatever the encoding of the XML."""

    def doctype(self, name: str, pubid: str, system: str) -> None:
        raise _unreadable(DAMAGED_MESSAGE)


_EXTRACTORS = {
    "application/pdf": _pdf_text,
    f"{_OOXML}wordprocessingml.document": _docx_text,
    f"{_OOXML}presentationml.presentation": _pptx_text,
    "text/plain": _plain_text,
    "text/markdown": _plain_text,
}
