"""Error responses in the format of the architecture document (section 3.3)."""

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse

from app.observability import correlation_id_from


class ApiError(Exception):
    """An error that becomes a JSON error response."""

    def __init__(self, status_code: int, code: str, message: str):
        super().__init__(message)
        self.status_code = status_code
        self.code = code
        self.message = message


def get_correlation_id(request: Request) -> str:
    """The id set for this request by the observability middleware (checked and safe to log)."""
    return getattr(request.state, "correlation_id", None) or correlation_id_from(request)


def error_response(request: Request, status_code: int, code: str, message: str) -> JSONResponse:
    """Build the error JSON and return the correlation id in the header too."""
    correlation_id = get_correlation_id(request)
    return JSONResponse(
        status_code=status_code,
        content={"error": {"code": code, "message": message}, "correlationId": correlation_id},
        headers={"X-Correlation-ID": correlation_id},
    )


def register_error_handlers(app: FastAPI) -> None:
    """Tell FastAPI how to turn errors into our JSON format."""

    @app.exception_handler(ApiError)
    async def handle_api_error(request: Request, error: ApiError) -> JSONResponse:
        return error_response(request, error.status_code, error.code, error.message)

    @app.exception_handler(RequestValidationError)
    async def handle_validation_error(request: Request, error: RequestValidationError) -> JSONResponse:
        first_problem = error.errors()[0]
        field = ".".join(str(part) for part in first_problem["loc"])
        message = f"Invalid value for {field}: {first_problem['msg']}"
        return error_response(request, 400, "VALIDATION_ERROR", message)