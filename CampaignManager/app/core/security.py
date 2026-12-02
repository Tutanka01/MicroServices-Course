"""JWT validation (ADR-05). Contract proposed by the Auth owner, pending team confirmation."""

from dataclasses import dataclass, field
from functools import lru_cache
from pathlib import Path
from typing import Annotated

import jwt
from fastapi import Depends, Request

from app.core.errors import ForbiddenError, UnauthorizedError

ISSUER = "brightfield-auth"
AUDIENCE = "brightfield-api"
KEY_ID = "auth-key-1"
ROLES = {"marketing_user", "platform_admin"}
PLATFORM_COMPANY_ID = "00000000-0000-0000-0000-000000000000"
REQUIRED_CLAIMS = ["exp", "iat", "iss", "aud", "userId", "companyId", "role"]


@dataclass(frozen=True)
class CurrentUser:
    user_id: str
    company_id: str
    role: str
    # Forwarded to internal services. repr=False keeps it out of any log of the user.
    raw_token: str = field(default="", repr=False)


def _invalid() -> UnauthorizedError:
    # One generic answer for every token problem, so nothing leaks to the caller.
    return UnauthorizedError("Invalid or missing token.", {"WWW-Authenticate": "Bearer"})


@lru_cache
def load_public_key(inline: str | None, path: Path | None) -> str | None:
    if inline:
        return inline
    try:
        return path.read_text() if path else None
    except OSError:
        return None


def get_current_user(request: Request) -> CurrentUser:
    settings = request.app.state.settings
    scheme, _, token = request.headers.get("authorization", "").partition(" ")
    if scheme.lower() != "bearer" or not token:
        raise _invalid()

    key = load_public_key(settings.jwt_public_key, settings.jwt_public_key_path)
    if key is None:  # the lifespan already warned about it at startup
        raise _invalid()

    try:
        if jwt.get_unverified_header(token).get("kid") != KEY_ID:
            raise jwt.InvalidTokenError("unexpected kid")
        claims = jwt.decode(
            token,
            key,
            algorithms=["RS256"],  # fixed in code, never taken from the token header
            audience=AUDIENCE,
            issuer=ISSUER,
            options={"require": REQUIRED_CLAIMS},
        )
    except jwt.PyJWTError:
        raise _invalid() from None

    user_id, company_id, role = claims["userId"], claims["companyId"], claims["role"]
    if not all(isinstance(v, str) for v in (user_id, company_id, role)) or role not in ROLES:
        raise _invalid()
    if role != "platform_admin" and company_id == PLATFORM_COMPANY_ID:
        raise _invalid()
    return CurrentUser(user_id, company_id, role, token)


def require_role(*roles: str):
    """Dependency factory: 403 INSUFFICIENT_ROLE unless the token role is one of roles."""

    def dependency(user: Annotated[CurrentUser, Depends(get_current_user)]) -> CurrentUser:
        if user.role not in roles:
            raise ForbiddenError("Insufficient role.")
        return user

    return dependency
