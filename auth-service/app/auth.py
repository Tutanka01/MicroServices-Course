"""JWT validation and role checks, following JWT_CONTRACT.md (same rules as the other services)."""

from dataclasses import dataclass
from typing import Annotated

import jwt
from fastapi import Depends, Request
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from app.db import PLATFORM_COMPANY_ID
from app.errors import ApiError
from app.tokens import ALGORITHM, AUDIENCE, ISSUER, KEY_ID

REQUIRED_CLAIMS = ["exp", "iat", "iss", "aud", "userId", "companyId", "role"]
MARKETING_USER = "marketing_user"
PLATFORM_ADMIN = "platform_admin"
VALID_ROLES = {MARKETING_USER, PLATFORM_ADMIN}

# Reads "Authorization: Bearer <token>". auto_error=False lets us return our own 401 error.
bearer_scheme = HTTPBearer(auto_error=False)


@dataclass(frozen=True)
class CurrentUser:
    """Who is calling, taken only from a valid token."""

    user_id: str
    company_id: str
    role: str


def invalid_token() -> ApiError:
    """Same answer for every token problem, so attackers get no hints."""
    return ApiError(401, "INVALID_TOKEN", "The access token is missing or invalid.")


def decode_token(token: str, public_key: str) -> CurrentUser:
    """Check the token and return the user inside it, or raise a 401 error."""
    try:
        # kid is only compared with the known name, never used as a path or URL
        if jwt.get_unverified_header(token).get("kid") != KEY_ID:
            raise invalid_token()
        claims = jwt.decode(
            token,
            public_key,
            algorithms=[ALGORITHM],  # pinned: "none" and "HS256" are refused
            audience=AUDIENCE,
            issuer=ISSUER,
            options={"require": REQUIRED_CLAIMS},
        )
    except jwt.PyJWTError as error:
        raise invalid_token() from error

    role = claims["role"]
    if role not in VALID_ROLES:
        raise invalid_token()
    # Only administrators belong to the fictitious platform company
    if role != PLATFORM_ADMIN and claims["companyId"] == PLATFORM_COMPANY_ID:
        raise invalid_token()
    return CurrentUser(user_id=claims["userId"], company_id=claims["companyId"], role=role)


def get_current_user(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> CurrentUser:
    """FastAPI dependency: the endpoint only runs if the token is valid."""
    if credentials is None:
        raise invalid_token()
    return decode_token(credentials.credentials, request.app.state.public_key)


def require_roles(*allowed_roles: str):
    """FastAPI dependency factory: only the given roles may call the endpoint (BR9)."""

    def check_role(user: Annotated[CurrentUser, Depends(get_current_user)]) -> CurrentUser:
        if user.role not in allowed_roles:
            raise ApiError(403, "INSUFFICIENT_ROLE", "Your role is not allowed to do this.")
        return user

    return check_role