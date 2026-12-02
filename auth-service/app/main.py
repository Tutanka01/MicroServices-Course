"""Auth & Company Service - entry point of the FastAPI application."""

from contextlib import asynccontextmanager

from fastapi import FastAPI

from app.config import load_settings
from app.db import EmailAlreadyRegistered, create_company_with_user, init_db
from app.errors import ApiError, register_error_handlers
from app.models import RegisterRequest, RegisterResponse
from app.passwords import hash_password


@asynccontextmanager
async def lifespan(app: FastAPI):
    """Runs once when the service starts (before yield) and when it stops (after yield)."""
    settings = load_settings()
    init_db(settings.database_path)
    yield


app = FastAPI(
    title="Auth & Company Service",
    description="Issues JWT access tokens (RS256) and manages companies, users and brand profiles.",
    version="0.1.0",
    lifespan=lifespan,
)
register_error_handlers(app)


@app.get("/health/live", tags=["operations"])
def health_live() -> dict:
    """Liveness check: answers while the process is running."""
    return {"status": "UP"}


@app.post("/api/v1/auth/register", status_code=201, tags=["auth"])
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
    return RegisterResponse(
        userId=ids["userId"],
        companyId=ids["companyId"],
        email=request.email,
        fullName=request.fullName,
        role="marketing_user",
    )