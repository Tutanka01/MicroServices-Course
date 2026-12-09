"""Tests for the File Service client, against a small fake File Service on this computer."""

import json
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import pytest

from app.files import LogoCheck, check_logo

FILE_ID = "file_" + "a" * 26
COMPANY_ID = "company-1"


@pytest.fixture
def fake_file_service():
    """Start a tiny HTTP server. Tests set server.status and server.body before calling it."""

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            server.requested_paths.append(self.path)
            data = json.dumps(server.body).encode()
            self.send_response(server.status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def log_message(self, *args):
            pass  # keep the test output clean

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.status, server.body, server.requested_paths = 200, {}, []
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    server.url = f"http://127.0.0.1:{server.server_address[1]}"
    yield server
    server.shutdown()
    server.server_close()


def test_logo_of_the_company_is_valid(fake_file_service):
    fake_file_service.body = {"fileId": FILE_ID, "companyId": COMPANY_ID, "kind": "logo"}

    assert check_logo(fake_file_service.url, FILE_ID, COMPANY_ID) is LogoCheck.VALID
    assert fake_file_service.requested_paths == [f"/internal/v1/files/{FILE_ID}?companyId={COMPANY_ID}"]


def test_file_that_is_not_a_logo_is_invalid(fake_file_service):
    fake_file_service.body = {"fileId": FILE_ID, "companyId": COMPANY_ID, "kind": "brief"}

    assert check_logo(fake_file_service.url, FILE_ID, COMPANY_ID) is LogoCheck.INVALID


def test_file_of_another_company_is_invalid(fake_file_service):
    fake_file_service.body = {"fileId": FILE_ID, "companyId": "company-2", "kind": "logo"}

    assert check_logo(fake_file_service.url, FILE_ID, COMPANY_ID) is LogoCheck.INVALID


def test_404_is_invalid(fake_file_service):
    fake_file_service.status = 404
    fake_file_service.body = {"error": {"code": "RESOURCE_NOT_FOUND", "message": "File not found."}}

    assert check_logo(fake_file_service.url, FILE_ID, COMPANY_ID) is LogoCheck.INVALID


def test_server_error_is_unavailable(fake_file_service):
    fake_file_service.status = 503

    assert check_logo(fake_file_service.url, FILE_ID, COMPANY_ID) is LogoCheck.UNAVAILABLE


def test_service_not_running_is_unavailable():
    # Nothing listens on port 9 of this computer
    assert check_logo("http://127.0.0.1:9", FILE_ID, COMPANY_ID) is LogoCheck.UNAVAILABLE