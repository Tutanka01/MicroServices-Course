"""Calls to the File Service: checks that a logoFileId is a logo of the company."""

import json
import urllib.error
import urllib.request
from enum import Enum
from urllib.parse import quote, urlencode

TIMEOUT_SECONDS = 2


class LogoCheck(Enum):
    VALID = "valid"  # the file exists, belongs to the company and is a logo
    INVALID = "invalid"  # unknown file, file of another company, or not a logo
    UNAVAILABLE = "unavailable"  # the File Service did not answer properly


def check_logo(file_service_url: str, file_id: str, company_id: str) -> LogoCheck:
    """Ask the File Service about a file (agreed with its owner on 2026-12-03)."""
    url = f"{file_service_url}/internal/v1/files/{quote(file_id)}?{urlencode({'companyId': company_id})}"
    try:
        with urllib.request.urlopen(url, timeout=TIMEOUT_SECONDS) as response:
            body = json.load(response)
    except urllib.error.HTTPError as error:
        # 404 = unknown file or file of another company (the File Service does not say which)
        return LogoCheck.INVALID if error.code == 404 else LogoCheck.UNAVAILABLE
    except (urllib.error.URLError, TimeoutError, ValueError):
        return LogoCheck.UNAVAILABLE
    if body.get("kind") == "logo" and body.get("companyId") == company_id:
        return LogoCheck.VALID
    return LogoCheck.INVALID