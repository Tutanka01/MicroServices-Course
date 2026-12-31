import codecs
import zipfile

import pytest

from src import brief_text
from src.brief_text import (
    DAMAGED_MESSAGE,
    NO_TEXT_MESSAGE,
    TOO_LARGE_MESSAGE,
    UNSUPPORTED_MESSAGE,
    extract_text,
)
from src.errors import NonRetryableTaskError
from tests.documents import (
    DOCX_TYPE,
    PDF_TYPE,
    PPTX_TYPE,
    SENTENCE,
    WORD_NS,
    docx,
    encrypted_pdf,
    paragraph,
    pdf,
    pptx,
    zipped,
)


@pytest.mark.parametrize(
    ("data", "content_type"),
    [
        (SENTENCE.encode("utf-8"), "text/plain; charset=utf-8"),
        (codecs.BOM_UTF8 + SENTENCE.encode("utf-8"), "text/markdown"),
        (SENTENCE.encode("cp1252"), "text/plain"),
        (SENTENCE.encode("utf-16"), "text/plain"),
        (SENTENCE.encode("utf-8") + b"\x00\x00", "Text/Plain"),
        (pdf(SENTENCE), PDF_TYPE),
        (encrypted_pdf(user_password=""), PDF_TYPE),  # owner restrictions only: readable
        (docx(paragraph(SENTENCE)), DOCX_TYPE),
        (pptx({1: SENTENCE}), PPTX_TYPE),
    ],
    ids=["utf8", "bom", "cp1252", "utf16", "nul", "pdf", "pdf-owner", "docx", "pptx"],
)
def test_every_format_gives_the_sentence(data, content_type):
    assert extract_text(data, content_type) == SENTENCE


def test_docx_keeps_document_order_tables_tabs_and_breaks():
    body = (
        '<w:p><w:pPr><w:tabs><w:tab w:val="left" w:pos="720"/></w:tabs></w:pPr>'
        "<w:r><w:t>Un</w:t><w:tab/><w:t>deux</w:t><w:br/><w:t>trois</w:t></w:r></w:p>"
        f"<w:tbl><w:tr><w:tc>{paragraph('cellule')}</w:tc></w:tr></w:tbl>"
        "<w:p/>"
        "<w:p><w:r><mc:AlternateContent>"
        f"<mc:Choice Requires='wps'>{paragraph('encadré')}</mc:Choice>"
        f"<mc:Fallback>{paragraph('encadré')}</mc:Fallback>"
        "</mc:AlternateContent></w:r></w:p>"
    )
    assert extract_text(docx(body), DOCX_TYPE) == "Un\tdeux\ntrois\ncellule\nencadré"


def test_pptx_slides_are_in_numeric_order():
    deck = pptx({10: "dix", 2: "deux", 1: "un"})
    assert extract_text(deck, PPTX_TYPE) == "un\ndeux\ndix"


def test_text_is_capped(monkeypatch):
    monkeypatch.setattr(brief_text, "MAX_TEXT_CHARS", 10)
    assert extract_text(b"a" * 50, "text/plain") == "a" * 10


def assert_unreadable(data: bytes, content_type: str, message: str) -> None:
    with pytest.raises(NonRetryableTaskError) as caught:
        extract_text(data, content_type)
    assert caught.value.code == "INPUT_UNREADABLE"
    assert caught.value.message == message


@pytest.mark.parametrize(
    ("data", "content_type"),
    [
        (pdf(""), PDF_TYPE),
        (docx(paragraph(" ")), DOCX_TYPE),
        (pptx({}), PPTX_TYPE),
        (b"", "text/plain"),
        (b" \n\x00 ", "text/markdown"),
    ],
    ids=["scanned-pdf", "empty-docx", "no-slides", "empty-file", "blank"],
)
def test_no_text(data, content_type):
    assert_unreadable(data, content_type, NO_TEXT_MESSAGE)


@pytest.mark.parametrize(
    ("data", "content_type"),
    [
        (b"not a pdf", PDF_TYPE),
        (b"not a zip", DOCX_TYPE),
        (zipped({"other.xml": "<a/>"}), DOCX_TYPE),
        (zipped({"word/document.xml": "<unclosed"}), DOCX_TYPE),
        (encrypted_pdf(user_password="secret"), PDF_TYPE),
        (b"\xff\xfe\x00", "text/plain"),
    ],
    ids=["pdf", "zip", "no-document", "xml", "encrypted-pdf", "utf16"],
)
def test_damaged_or_protected(data, content_type):
    assert_unreadable(data, content_type, DAMAGED_MESSAGE)


@pytest.mark.parametrize("encoding", ["utf-8", "utf-16"])
def test_dtd_is_refused(encoding):
    xml = (
        f'<?xml version="1.0" encoding="{encoding}"?>'
        '<!DOCTYPE d [<!ENTITY a "boom boom">]>'
        f'<w:document xmlns:w="{WORD_NS}"><w:p><w:r><w:t>&a;</w:t></w:r></w:p></w:document>'
    )
    data = zipped({"word/document.xml": xml.encode(encoding)})
    assert_unreadable(data, DOCX_TYPE, DAMAGED_MESSAGE)


def test_zip_bomb_is_refused():
    data = docx(paragraph("a" * (brief_text.MAX_XML_BYTES + 1)))
    assert len(data) < 100_000
    assert_unreadable(data, DOCX_TYPE, TOO_LARGE_MESSAGE)


def test_xml_limit_is_shared_by_all_slides(monkeypatch):
    monkeypatch.setattr(brief_text, "MAX_XML_BYTES", 300)
    assert_unreadable(pptx({1: "un", 2: "deux", 3: "trois"}), PPTX_TYPE, TOO_LARGE_MESSAGE)


def test_lying_declared_size_is_refused():
    data = bytearray(docx(paragraph("a" * 5000)))
    central = data.index(b"PK\x01\x02")
    data[central + 24 : central + 28] = (10).to_bytes(4, "little")  # declared uncompressed size
    assert_unreadable(bytes(data), DOCX_TYPE, DAMAGED_MESSAGE)


def test_unbounded_compression_is_refused():
    data = zipped({"word/document.xml": "<a/>"}, compression=zipfile.ZIP_BZIP2)
    assert_unreadable(data, DOCX_TYPE, DAMAGED_MESSAGE)


@pytest.mark.parametrize("content_type", ["image/png", "application/octet-stream", ""])
def test_unexpected_content_type(content_type):
    assert_unreadable(b"hello", content_type, UNSUPPORTED_MESSAGE)
