"""Auth & Company Service - entry point of the FastAPI application."""

import json
import logging
from contextlib import asynccontextmanager
from typing import Annotated

from fastapi import Depends, FastAPI, Path, Query, Request
from fastapi.responses import JSONResponse, Response
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest

from app.auth import MARKETING_USER, CurrentUser, require_roles
from app.config import load_settings
from app.db import (
    EmailAlreadyRegistered,
    create_company_with_user,
    create_profile_version,
    database_is_ready,
    find_user_by_email,
    get_current_profile,
    get_profile_version,
    init_db,
)
from app.errors import ApiError, register_error_handlers
from app.files import LogoCheck, check_logo
from app.internal import internal_only
from app.observability import (
    LOGINS,
    PROFILE_VERSIONS,
    REGISTRATIONS,
    add_observability,
    log_event,
    setup_logging,
)
from app.models import (
    BrandProfileResponse,
    BrandProfileUpdate,
    InternalBrandProfileResponse,
    LoginRequest,
    LoginResponse,
    PublicKeyResponse,
    RegisterRequest,
    RegisterResponse,
)
from app.passwords import hash_password, verify_password
from app.responses import errors, without_422
from app.tokens import (
    ALGORITHM,
    KEY_ID,
    TOKEN_LIFETIME,
    create_access_token,
    load_private_key,
    public_key_pem,
)


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Runs once when the service starts (before yield) and when it stops (after yield)."""
    setup_logging()
    settings = load_settings()
    init_db(settings.database_path)
    # Without its signing key the service cannot work: stop now with a clear message
    app.state.private_key = load_private_key(settings.jwt_private_key_path)
    # The public half checks the tokens of the protected endpoints
    app.state.public_key = public_key_pem(app.state.private_key)
    # Used when the email does not exist, so that answer takes as long as a wrong password
    app.state.dummy_hash = hash_password("not-a-real-password", settings.bcrypt_rounds)
    log_event("service_started")
    yield
    log_event("service_stopped")


app = FastAPI(
    title="Auth & Company Service",
    description="Issues JWT access tokens (RS256) and manages companies, users and brand profiles.",
    version="0.1.0",
    lifespan=lifespan,
)
register_error_handlers(app)
add_observability(app)
without_422(app)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}


@app.get("/health/ready", tags=["operations"], responses={503: {"description": "The database or the signing key is not available."}})
def health_ready(request: Request) -> JSONResponse:
    """Readiness check: 200 only when the service can really work (database + signing key), else 503."""
    settings = load_settings()
    checks = {
        "database": "UP" if database_is_ready(settings.database_path) else "DOWN",
        "signingKey": "UP" if getattr(request.app.state, "private_key", None) is not None else "DOWN",
    }
    ready = all(state == "UP" for state in checks.values())
    return JSONResponse(
        status_code=200 if ready else 503,
        content={"status": "UP" if ready else "DOWN", "checks": checks},
    )


@app.get("/metrics", include_in_schema=False, dependencies=[Depends(internal_only)])
def metrics() -> Response:
    """Prometheus metrics (requests, times, logins...). Read by Prometheus on the backend network."""
    return Response(generate_latest(), media_type=CONTENT_TYPE_LATEST)


@app.post(
    "/api/v1/auth/register",
    status_code=201,
    tags=["auth"],
    responses=errors(VALIDATION_ERROR=400, CONFLICT=409),
)
def register(request: RegisterRequest) -> RegisterResponse:
    """Create a new company and its first marketing user (FR1)."""
    settings = load_settings()
    password_hash = hash_password(request.password, settings.bcrypt_rounds)
    try:
        ids = create_company_with_user(
            settings.database_path, request.companyName, request.email, request.fullName, password_hash
        )
    except EmailAlreadyRegistered as error:
        raise ApiError(409, "CONFLICT", "This email is already registered.") from error
    REGISTRATIONS.inc()
    log_event("company_registered", companyId=ids["companyId"], userId=ids["userId"])
    return RegisterResponse(
        userId=ids["userId"],
        companyId=ids["companyId"],
        email=request.email,
        fullName=request.fullName,
        role="marketing_user",
    )


@app.post(
    "/api/v1/auth/login",
    tags=["auth"],
    responses=errors(VALIDATION_ERROR=400, INVALID_CREDENTIALS=401),
)
def login(body: LoginRequest, request: Request) -> LoginResponse:
    """Check email and password, and return a signed access token (FR1)."""
    settings = load_settings()
    user = find_user_by_email(settings.database_path, body.email)
    # Always run bcrypt, even for an unknown email, so the time does not reveal which emails exist
    stored_hash = user["password_hash"] if user else request.app.state.dummy_hash
    password_ok = verify_password(body.password, stored_hash)
    if user is None or not password_ok:
        LOGINS.labels("failure").inc()
        log_event("login_failed", logging.WARNING)  # never the email or the password
        # Same answer for "unknown email" and "wrong password"
        raise ApiError(401, "INVALID_CREDENTIALS", "Invalid email or password.")
    token = create_access_token(request.app.state.private_key, user["id"], user["company_id"], user["role"])
    LOGINS.labels("success").inc()
    log_event("login_succeeded", userId=user["id"], companyId=user["company_id"], role=user["role"])
    return LoginResponse(accessToken=token, expiresIn=int(TOKEN_LIFETIME.total_seconds()))


@app.get(
    "/internal/v1/auth/public-key",
    tags=["internal"],
    dependencies=[Depends(internal_only)],
    responses=errors(RESOURCE_NOT_FOUND=404),
)
def get_public_key(request: Request) -> PublicKeyResponse:
    """getPublicKey() of IAuth: the key that checks the tokens (it is not secret)."""
    return PublicKeyResponse(kid=KEY_ID, algorithm=ALGORITHM, publicKeyPem=request.app.state.public_key)


def to_profile_response(row: dict) -> BrandProfileResponse:
    """Turn a brand_profile_versions row into the API shape."""
    return BrandProfileResponse(
        companyId=row["company_id"],
        version=row["version"],
        name=row["name"],
        logoFileId=row["logo_file_id"],
        colours=json.loads(row["colours"]),
        mission=row["mission"],
        vision=row["vision"],
        background=row["background"],
        website=row["website"],
        audience=row["audience"],
        tone=row["tone"],
        updatedAt=row["created_at"],
    )


@app.get(
    "/api/v1/company/profile",
    tags=["company"],
    responses=errors(INVALID_TOKEN=401, INSUFFICIENT_ROLE=403, RESOURCE_NOT_FOUND=404),
)
def get_company_profile(
    user: Annotated[CurrentUser, Depends(require_roles(MARKETING_USER))],
) -> BrandProfileResponse:
    """The current brand profile of the caller's company (FR3). The company comes only from the token."""
    settings = load_settings()
    row = get_current_profile(settings.database_path, user.company_id)
    if row is None:
        raise ApiError(404, "RESOURCE_NOT_FOUND", "Brand profile not found.")
    return to_profile_response(row)


@app.put(
    "/api/v1/company/profile",
    tags=["company"],
    responses=errors(
        VALIDATION_ERROR=400,
        INVALID_TOKEN=401,
        INSUFFICIENT_ROLE=403,
        RESOURCE_NOT_FOUND=404,
        SERVICE_UNAVAILABLE=503,
    ),
)
def update_company_profile(
    body: BrandProfileUpdate,
    user: Annotated[CurrentUser, Depends(require_roles(MARKETING_USER))],
) -> BrandProfileResponse:
    """Replace the brand profile of the caller's company. Each save creates a new version (FR3, BR5)."""
    settings = load_settings()
    current = get_current_profile(settings.database_path, user.company_id)
    if current is None:
        raise ApiError(404, "RESOURCE_NOT_FOUND", "Brand profile not found.")
    # Only ask the File Service when the logo changes
    if body.logoFileId is not None and body.logoFileId != current["logo_file_id"]:
        result = check_logo(settings.file_service_url, body.logoFileId, user.company_id)
        if result is LogoCheck.INVALID:
            raise ApiError(400, "VALIDATION_ERROR", "logoFileId is not a logo uploaded by your company.")
        if result is LogoCheck.UNAVAILABLE:
            raise ApiError(503, "SERVICE_UNAVAILABLE", "The logo cannot be checked right now. Try again later.")
    row = create_profile_version(settings.database_path, user.company_id, body.model_dump(), user.user_id)
    PROFILE_VERSIONS.inc()
    log_event("brand_profile_updated", companyId=user.company_id, userId=user.user_id, version=row["version"])
    return to_profile_response(row)




# Same id format as the File Service accepts (UUIDs fit)
COMPANY_ID_PATTERN = r"^[A-Za-z0-9_-]{1,64}$"
BRAND_VERSION_PATTERN = r"^brand_v[1-9][0-9]*$"


@app.get(
    "/internal/v1/companies/{companyId}/profile",
    tags=["internal"],
    dependencies=[Depends(internal_only)],
    responses=errors(VALIDATION_ERROR=400, RESOURCE_NOT_FOUND=404),
)
def get_company_profile_internal(
    companyId: Annotated[str, Path(pattern=COMPANY_ID_PATTERN)],
    version: Annotated[str | None, Query(pattern=BRAND_VERSION_PATTERN)] = None,
) -> InternalBrandProfileResponse:
    """getCompanyProfile() of IAuth, for the workers: one profile version, the current one by default.

    Old versions are always returned (current = false): a campaign keeps the version it started with (BR5).
    """
    settings = load_settings()
    row = get_profile_version(settings.database_path, companyId, version)
    if row is None:
        raise ApiError(404, "RESOURCE_NOT_FOUND", "Brand profile not found.")
    profile = to_profile_response(row)
    return InternalBrandProfileResponse(**profile.model_dump(), current=bool(row["is_current"]))