"""Unified error model (SAD section 3.3): {"error": {"code", "message"}, "correlationId"}."""

import structlog
from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from starlette.exceptions import HTTPException as StarletteHTTPException

log = structlog.get_logger()


class AppError(Exception):
    status_code = 500
    code = "INTERNAL_ERROR"

    def __init__(self, message: str, headers: dict[str, str] | None = None) -> None:
        super().__init__(message)
        self.message = message
        self.headers = headers


class NotFoundError(AppError):
    status_code, code = 404, "RESOURCE_NOT_FOUND"


class UnauthorizedError(AppError):
    status_code, code = 401, "INVALID_TOKEN"


class ForbiddenError(AppError):
    status_code, code = 403, "INSUFFICIENT_ROLE"


class ValidationFailedError(AppError):
    status_code, code = 400, "VALIDATION_ERROR"


class ConflictError(AppError):
    status_code, code = 409, "CONFLICT"


class FileTooLargeError(AppError):
    status_code, code = 413, "FILE_TOO_LARGE"


class UnsupportedFileTypeError(AppError):
    status_code, code = 415, "UNSUPPORTED_FILE_TYPE"


class RateLimitError(AppError):
    status_code, code = 429, "RATE_LIMIT_EXCEEDED"

    def __init__(self, message: str, retry_after_s: int) -> None:
        super().__init__(message, {"Retry-After": str(retry_after_s)})


class ServiceUnavailableError(AppError):
    status_code, code = 503, "SERVICE_UNAVAILABLE"

    def __init__(self, message: str, retry_after_s: int) -> None:
        super().__init__(message, {"Retry-After": str(retry_after_s)})


def _response(
    request: Request,
    status: int,
    code: str,
    message: str,
    headers: dict[str, str] | None = None,
) -> JSONResponse:
    cid = request.scope.get("state", {}).get("correlation_id")
    body = {"error": {"code": code, "message": message}, "correlationId": cid}
    return JSONResponse(body, status_code=status, headers=headers)


def register_error_handlers(app: FastAPI) -> None:
    @app.exception_handler(AppError)
    async def _app_error(request: Request, exc: AppError) -> JSONResponse:
        return _response(request, exc.status_code, exc.code, exc.message, exc.headers)

    @app.exception_handler(RequestValidationError)
    async def _validation(request: Request, exc: RequestValidationError) -> JSONResponse:
        # Only field paths, never the submitted values (they may hold personal data).
        fields = ", ".join(".".join(str(p) for p in e["loc"]) for e in exc.errors())
        return _response(request, 400, "VALIDATION_ERROR", f"Invalid fields: {fields}")

    @app.exception_handler(StarletteHTTPException)
    async def _http(request: Request, exc: StarletteHTTPException) -> JSONResponse:
        code = "RESOURCE_NOT_FOUND" if exc.status_code == 404 else "HTTP_ERROR"
        return _response(request, exc.status_code, code, str(exc.detail), exc.headers)

    @app.exception_handler(Exception)
    async def _unhandled(request: Request, exc: Exception) -> JSONResponse:
        # Runs outside CorrelationIdMiddleware, so the header is added here.
        log.exception("unhandled_error")
        cid = request.scope.get("state", {}).get("correlation_id")
        headers = {"X-Correlation-ID": cid} if cid else None
        return _response(request, 500, "INTERNAL_ERROR", "Internal server error.", headers)
