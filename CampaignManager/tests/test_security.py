import time
from pathlib import Path
from typing import Annotated

import jwt
import pytest
from fastapi import Depends, FastAPI
from fastapi.testclient import TestClient

from app.config import Settings
from app.core.errors import register_error_handlers
from app.core.security import PLATFORM_COMPANY_ID, CurrentUser, get_current_user, require_role
from app.main import create_app
from tests.utils.tokens import COMPANY_ID, generate_keypair, make_token, payload

MARKETING_ONLY = require_role("marketing_user")
PRIVATE, PUBLIC = generate_keypair()
OTHER_PRIVATE, _ = generate_keypair()

INVALID_TOKENS = {
    "expired": make_token(PRIVATE, exp=int(time.time()) - 10),
    "signed-with-another-key": make_token(OTHER_PRIVATE),
    "wrong-audience": make_token(PRIVATE, aud="other"),
    "wrong-issuer": make_token(PRIVATE, iss="other"),
    "missing-company": make_token(PRIVATE, drop=("companyId",)),
    "missing-exp": make_token(PRIVATE, drop=("exp",)),
    "wrong-kid": make_token(PRIVATE, headers={"kid": "evil"}),
    "missing-kid": make_token(PRIVATE, headers={}),
    "unknown-role": make_token(PRIVATE, role="superuser"),
    "platform-company-for-a-user": make_token(PRIVATE, companyId=PLATFORM_COMPANY_ID),
    "non-string-company": make_token(PRIVATE, companyId=123),
    "alg-none": jwt.encode(payload(), None, algorithm="none", headers={"kid": "auth-key-1"}),
    "hs256": jwt.encode(payload(), "x" * 32, algorithm="HS256", headers={"kid": "auth-key-1"}),
    "garbage": "not-a-jwt",
}


def _client(settings: Settings | None = None) -> TestClient:
    app = FastAPI()
    app.state.settings = settings or Settings(jwt_public_key=PUBLIC, jwt_public_key_path=None)
    register_error_handlers(app)

    @app.get("/me")
    def me(user: Annotated[CurrentUser, Depends(get_current_user)]) -> dict:
        return {"companyId": user.company_id, "role": user.role}

    @app.get("/marketing")
    def marketing(user: Annotated[CurrentUser, Depends(MARKETING_ONLY)]) -> dict:
        return {"companyId": user.company_id}

    return TestClient(app)


def _bearer(token: str) -> dict:
    return {"Authorization": f"Bearer {token}"}


def test_valid_token_returns_company_from_the_token() -> None:
    response = _client().get("/marketing", headers=_bearer(make_token(PRIVATE)))

    assert response.status_code == 200
    assert response.json() == {"companyId": COMPANY_ID}


@pytest.mark.parametrize("token", INVALID_TOKENS.values(), ids=INVALID_TOKENS.keys())
def test_invalid_token_is_401_with_one_generic_message(token: str) -> None:
    response = _client().get("/marketing", headers=_bearer(token))

    assert response.status_code == 401
    assert response.json()["error"] == {
        "code": "INVALID_TOKEN",
        "message": "Invalid or missing token.",
    }
    assert response.headers["WWW-Authenticate"] == "Bearer"


@pytest.mark.parametrize(
    "headers", [{}, {"Authorization": "Basic abc"}, {"Authorization": "Bearer"}]
)
def test_missing_or_malformed_authorization_header_is_401(headers: dict) -> None:
    assert _client().get("/marketing", headers=headers).status_code == 401


def test_platform_admin_is_valid_but_forbidden_on_marketing_routes() -> None:
    token = make_token(PRIVATE, role="platform_admin", companyId=PLATFORM_COMPANY_ID)
    client = _client()

    forbidden = client.get("/marketing", headers=_bearer(token))
    allowed = client.get("/me", headers=_bearer(token))

    assert forbidden.status_code == 403
    assert forbidden.json()["error"]["code"] == "INSUFFICIENT_ROLE"
    assert allowed.status_code == 200
    assert allowed.json()["role"] == "platform_admin"


def test_no_public_key_configured_is_401() -> None:
    client = _client(Settings(jwt_public_key=None, jwt_public_key_path=None))

    response = client.get("/marketing", headers=_bearer(make_token(PRIVATE)))

    assert response.status_code == 401


def test_public_key_is_read_from_a_file(tmp_path: Path) -> None:
    key_file = tmp_path / "public.pem"
    key_file.write_text(PUBLIC)
    client = _client(Settings(jwt_public_key=None, jwt_public_key_path=key_file))

    response = client.get("/marketing", headers=_bearer(make_token(PRIVATE)))

    assert response.status_code == 200


def test_repr_of_the_user_does_not_leak_the_token() -> None:
    user = CurrentUser("u", "c", "marketing_user", raw_token="secret-token")

    assert "secret-token" not in repr(user)


def test_startup_warns_when_no_public_key_is_configured(capsys: pytest.CaptureFixture) -> None:
    app = create_app(Settings(jwt_public_key=None, jwt_public_key_path=None))

    with TestClient(app):
        pass

    assert "jwt_public_key_not_configured" in capsys.readouterr().out
