"""JWT validation and role checks, following auth-service/JWT_CONTRACT.md."""

from dataclasses import dataclass
from typing import Annotated

import jwt
from fastapi import Depends
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer

from app.config import load_settings
from app.errors import ApiError

# Values from the JWT contract
ALGORITHM = "RS256"
ISSUER = "brightfield-auth"
AUDIENCE = "brightfield-api"
KNOWN_KEY_IDS = {"auth-key-1"}
REQUIRED_CLAIMS = ["exp", "iat", "iss", "aud", "userId", "companyId", "role"]
PLATFORM_COMPANY_ID = "00000000-0000-0000-0000-000000000000"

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


def read_public_key(path: str) -> str:
    """Read the PEM public key used to check token signatures."""
    with open(path, encoding="utf-8") as key_file:
        return key_file.read()


def decode_token(token: str, public_key: str) -> CurrentUser:
    """Check the token and return the user inside it, or raise a 401 error."""
    try:
        header = jwt.get_unverified_header(token)
        # kid is only compared with known names, never used as a path or URL
        if header.get("kid") not in KNOWN_KEY_IDS:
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
    if role != PLATFORM_ADMIN and claims["companyId"] == PLATFORM_COMPANY_ID:
        raise invalid_token()
    return CurrentUser(user_id=claims["userId"], company_id=claims["companyId"], role=role)


def get_current_user(
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer_scheme)],
) -> CurrentUser:
    """FastAPI dependency: the endpoint only runs if the token is valid."""
    if credentials is None:
        raise invalid_token()
    settings = load_settings()
    try:
        public_key = read_public_key(settings.jwt_public_key_path)
    except OSError as error:
        raise ApiError(503, "SERVICE_UNAVAILABLE", "Token validation is not available.") from error
    return decode_token(credentials.credentials, public_key)


def require_roles(*allowed_roles: str):
    """FastAPI dependency factory: only the given roles may call the endpoint (BR9)."""

    def check_role(user: Annotated[CurrentUser, Depends(get_current_user)]) -> CurrentUser:
        if user.role not in allowed_roles:
            raise ApiError(403, "INSUFFICIENT_ROLE", "Your role is not allowed to do this.")
        return user

    return check_role